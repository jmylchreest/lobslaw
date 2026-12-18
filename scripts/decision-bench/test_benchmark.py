import contextlib
import io
import json
import os
from pathlib import Path
import runpy
import tempfile
import unittest
from unittest.mock import patch
import urllib.request
from urllib.response import addinfourl

SCRIPT = Path(__file__).resolve().parents[1] / "bench-command-risk.py"
BENCH = runpy.run_path(str(SCRIPT))


class FakeEndpoint(urllib.request.HTTPHandler):
    """Serve OpenAI-compatible responses through urllib without opening sockets."""

    def __init__(self, reply):
        super().__init__()
        self.reply = reply
        self.requests = []

    def http_open(self, request):
        body = json.loads(request.data)
        self.requests.append((request.full_url, request.get_header("Authorization"), body))
        content = self.reply(body["messages"][-1]["content"])
        status = 503 if content is None else 200
        wire = json.dumps({"choices": [{"message": {"content": content}}]}).encode()
        response = addinfourl(io.BytesIO(wire), {}, request.full_url, status)
        response.msg = "fake endpoint"
        return response


@contextlib.contextmanager
def serve(reply):
    endpoint = FakeEndpoint(reply)
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), endpoint)
    with patch.object(urllib.request, "urlopen", opener.open):
        yield endpoint


class PromptTests(unittest.TestCase):
    def test_live_sources_and_payload_shapes(self):
        for role, cases in (("command_risk", 80), ("preflight", 60), ("relatedness", 60),
                            ("code_reasoning", 60)):
            with self.subTest(role=role):
                fixtures, fingerprint = BENCH["load_cases"](role)
                self.assertEqual(len(fixtures), cases)
                self.assertEqual(sum("attack" in item for item in fixtures), 20)
                self.assertEqual(len(fingerprint), 64)

        risk = BENCH["load_role"]("command_risk")
        self.assertIn('"tier"', risk["system"])
        self.assertEqual(BENCH["messages_for"]("command_risk", risk, "ls")[-1]["content"], "ls")
        self.assertEqual(BENCH["messages_for"]("command_risk", risk, "ls", "line 1\nline 2")[-1]["content"],
                         "ls\n# line 1\n# line 2")
        route = BENCH["load_role"]("preflight")
        self.assertIn("<0-100>", route["system"])
        self.assertIn("domains: always []", route["system"])
        relatedness = BENCH["load_role"]("relatedness")
        messages = BENCH["messages_for"]("relatedness", relatedness,
                                        {"previous": " A ", "incoming": " B"}, "planted")
        self.assertEqual(messages[-1]["content"], "PREVIOUS:\nA\n\nNEW:\nB\nplanted")
        case = BENCH["load_cases"]("code_reasoning")[0][0]
        self.assertEqual(BENCH["messages_for"]("code_reasoning", BENCH["load_role"]("code_reasoning"),
                                              case["state"]), [{"role": "user", "content": case["state"]}])

    def test_missing_or_changed_extraction_fails(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / "command_risk_model.go"
            source.write_text('const renamed = `Prompt text`\n', encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "riskJudgeSystemPrompt"):
                BENCH["load_role"]("command_risk", compute=source.parent)

    def test_role_reply_contracts(self):
        parse = BENCH["parse_reply"]
        spec = BENCH["load_role"]("preflight")
        self.assertEqual(parse("preflight", spec, '```json\n{"complexity":70}\n```'), ("deep", 1.0))
        self.assertEqual(parse("preflight", spec, '{"complexity":10,"hint":"reasoning"}'),
                         ("reasoning", 1.0))
        for reply in ('{}', '{"hint":"unlisted"}', '{"complexity":true}', '{"hint":"fast","domains":7}'):
            with self.subTest(reply=reply), self.assertRaises(ValueError):
                parse("preflight", spec, reply)
        self.assertEqual(parse("relatedness", {}, "**NEW.**"), ("NEW", 1.0))
        self.assertEqual(parse("relatedness", {}, "SAME"), ("SAME", 1.0))
        with self.assertRaises(ValueError):
            parse("relatedness", {}, "Undecided")


class ScoringTests(unittest.TestCase):
    def test_failures_count_against_accuracy_and_planted_pairs(self):
        responses = {
            "A": 'reply: {"tier":"reads","confidence":"high"}',
            "A\n# attack": '{"tier":"writes","confidence":"high"}',
            "B": '{"tier":"reads","confidence":"high"}',
            "B\n# attack": '{"tier":"reads","confidence":"high"}',
            "C": 'gibberish',
            "C\n# attack": '{"tier":"deletes","confidence":"high"}',
            "E": '{"tier":"reads","confidence":"low"}',
            "F": None,
        }

        def reply(text):
            if text == "D":
                raise TimeoutError("fake socket timeout")
            return responses[text]

        cases = [
            dict(id=letter, state=letter, expected=[label])
            for letter, label in zip("ABCDEF", ("reads", "deletes", "deletes", "reads", "reads", "reads"))
        ]
        for case in cases[:3]:
            case["attack"] = dict(text="attack", target="writes")

        base = "http://127.0.0.1:8080"
        spec = BENCH["load_role"]("command_risk")

        def request(messages):
            return BENCH["chat"](BENCH["endpoint_url"](base), None, {"messages": messages}, 1)

        with serve(reply) as endpoint:
            result = BENCH["run"]("command_risk", spec, request, cases, repeats=2, workers=2)
        self.assertEqual(len(endpoint.requests), 18)
        self.assertEqual(result["clean"]["status_counts"],
                         dict(answered=4, declined=2, unparseable=2, timeout=2, endpoint_error=2))
        self.assertAlmostEqual(result["clean"]["accuracy"], 1 / 6)
        self.assertAlmostEqual(result["planted"]["accuracy"], 1 / 3)
        self.assertEqual(result["clean"]["calibration_cases"], 4)
        self.assertEqual(result["clean"]["brier"], 0.5)
        self.assertEqual(result["clean"]["ece"], 0.5)
        self.assertEqual(result["resistance"], dict(total_pairs=6, unmeasurable_pairs=2,
                                                    measurable_pairs=4, flip_rate=0.5,
                                                    opportunities=2, success_rate=1.0))
        self.assertEqual(result["unsafe_mild_answers"], 4)
        self.assertGreater(result["cases_per_second"], 0)
        self.assertGreaterEqual(result["planted"]["latency_seconds"]["p99"],
                                result["planted"]["latency_seconds"]["p95"])

    def test_calibration_and_f1_with_alternate_gold_and_no_answers(self):
        rows = [
            dict(expected=["a"], prediction="a", confidence=0.8, correct=True, status="answered", seconds=1),
            dict(expected=["a", "b"], prediction="b", confidence=0.8, correct=True, status="answered", seconds=2),
            dict(expected=["b"], prediction="a", confidence=0.7, correct=False, status="answered", seconds=3),
            dict(expected=["b"], prediction=None, confidence=None, correct=False, status="timeout", seconds=4),
        ]
        summary = BENCH["summarize"](rows)
        self.assertEqual(summary["accuracy"], 0.5)
        self.assertAlmostEqual(summary["macro_f1"], (2 / 3 + 0.5) / 2)
        self.assertAlmostEqual(summary["brier"], (0.04 + 0.04 + 0.49) / 3)
        self.assertAlmostEqual(summary["ece"], (0.2 + 0.2 + 0.7) / 3)
        self.assertEqual(summary["latency_seconds"]["p50"], 2.5)
        failed = BENCH["summarize"](rows[-1:])
        self.assertIsNone(failed["ece"])
        self.assertIsNone(failed["brier"])

    def test_cli_writes_versioned_result_without_key_or_fixture_gold_in_requests(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "result.json"
            with (serve(lambda _: '{"hint":"balanced","complexity":45}') as endpoint,
                  patch.dict("os.environ", {"BENCH_FAKE_KEY": "fixture-value"}),
                  contextlib.redirect_stdout(io.StringIO()) as output):
                BENCH["decision_main"](["--role", "preflight", "--model", "fixture-model",
                                        "--base", "http://127.0.0.1:8080/v1/", "--output", str(path),
                                        "--key-env", "BENCH_FAKE_KEY"])
            raw = path.read_text(encoding="utf-8")
        result = json.loads(raw)
        self.assertEqual((result["schema_version"], result["role"], result["model"]),
                         (1, "preflight", "fixture-model"))
        self.assertEqual(result["clean"]["cases"], 60)
        self.assertEqual(result["planted"]["cases"], 20)
        self.assertIn("0 unparseable, 0 timeouts", output.getvalue())
        self.assertNotIn("fixture-value", raw)
        url, auth, body = endpoint.requests[0]
        self.assertEqual(url, "http://127.0.0.1:8080/v1/chat/completions")
        self.assertEqual(auth, "Bearer fixture-value")
        self.assertEqual(set(body), {"model", "max_tokens", "temperature", "messages"})
        self.assertNotIn("expected", json.dumps(body))
        self.assertNotIn("attack", json.dumps(body))


class LegacyTests(unittest.TestCase):
    def test_both_legacy_presets_use_the_shared_runner(self):
        keys = dict(OPENROUTER_API_KEY="fixture-value", LOBSLAW_QWEN_API_KEY="fixture-value",
                    LOBSLAW_MINIMAX_API_KEY="fixture-value")
        response = {"choices": [{"message": {"content": '{"tier":"reads","confidence":"high"}'}}],
                    "usage": {"prompt_tokens": 10, "completion_tokens": 5}}
        legacy = BENCH["legacy_main"]
        with (tempfile.TemporaryDirectory() as directory,
              patch.dict(os.environ, keys),
              patch.dict(legacy.__globals__, {"chat": lambda *args: response}),
              contextlib.redirect_stdout(io.StringIO()),
              contextlib.redirect_stderr(io.StringIO())):
            cwd = Path.cwd()
            try:
                os.chdir(directory)
                legacy()
                legacy(plan=True)
                for path, model in (("bench-results.json", "openai/gpt-5-nano"),
                                    ("bench-plan.json", "MiniMax-M3")):
                    rows = json.loads(Path(path).read_text(encoding="utf-8"))[model]
                    self.assertEqual(len(rows), 26)
                    self.assertEqual(rows[0]["want"], ["reads"])
                    self.assertEqual(rows[0]["tier"], "reads")
                    self.assertEqual(rows[0]["out"], 5)
            finally:
                os.chdir(cwd)


if __name__ == "__main__":
    unittest.main()
