import contextlib
from email.message import Message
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


class FakeEndpoint:
    """Serve OpenAI-compatible responses through urllib without opening sockets."""

    def __init__(self, reply, redirect=None, redirect_body=b""):
        self.reply = reply
        self.redirect = redirect
        self.redirect_body = redirect_body
        self.requests = []

    def http_open(self, request):
        body = json.loads(request.data) if request.data else None
        self.requests.append((request.full_url, request.get_header("Authorization"), body))
        headers = Message()
        if self.redirect and len(self.requests) == 1:
            headers["location"] = self.redirect
            status, wire = 302, self.redirect_body
        else:
            content = self.reply(body["messages"][-1]["content"] if body else "")
            status = 503 if content is None else 200
            wire = (content if isinstance(content, bytes)
                    else json.dumps({"choices": [{"message": {"content": content}}]}).encode())
        response = addinfourl(io.BytesIO(wire), headers, request.full_url, status)
        response.msg = "fake endpoint"
        return response


@contextlib.contextmanager
def serve(reply, redirect=None, redirect_body=b""):
    endpoint = FakeEndpoint(reply, redirect, redirect_body)
    with (patch.object(urllib.request, "getproxies", return_value={}),
          patch.object(urllib.request.HTTPHandler, "http_open", endpoint.http_open)):
        yield endpoint


class EndpointTests(unittest.TestCase):
    def test_authenticated_cross_origin_redirect_is_refused(self):
        url = "http://127.0.0.1:8080/v1/chat/completions"
        location = "http://127.0.0.1:8081/redirect-target"
        with serve(lambda _: "unused", redirect=location) as endpoint:
            try:
                with self.assertRaisesRegex(OSError, "redirect.*127[.]0[.]0[.]1:8081/redirect-target"):
                    BENCH["chat_request"](url, "fixture-value", 1)({})
            finally:
                self.assertEqual(endpoint.requests, [(url, "Bearer fixture-value", {})])

    def test_unauthenticated_redirect_and_response_limit(self):
        url = "http://127.0.0.1:8080/v1/chat/completions"
        location = "http://127.0.0.1:8081/redirect-target"
        with serve(lambda _: "fixture", redirect=location) as endpoint:
            BENCH["chat_request"](url, None, 1)({})
            self.assertEqual(endpoint.requests, [(url, None, {}), (location, None, None)])
        with serve(lambda _: "unused", redirect=location, redirect_body=b"x" * (1024 * 1024 + 1)) as endpoint:
            with self.assertRaisesRegex(OSError, "response.*exceeds"):
                BENCH["chat_request"](url, None, 1)({})
            self.assertEqual(endpoint.requests, [(url, None, {})])

    def test_non_loopback_http_key_requires_opt_in(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "result.json"
            args = ["--role", "code_reasoning", "--model", "fixture-model",
                    "--base", "http://remote.example", "--output", str(path),
                    "--key-env", "BENCH_FAKE_KEY"]
            with (serve(lambda _: "true") as endpoint,
                  patch.dict(os.environ, {"BENCH_FAKE_KEY": "fixture-value"}),
                  contextlib.redirect_stderr(io.StringIO()) as errors,
                  contextlib.redirect_stdout(io.StringIO())):
                with self.assertRaises(SystemExit):
                    BENCH["decision_main"](args)
                self.assertIn("--allow-insecure-key", errors.getvalue())
                self.assertEqual(endpoint.requests, [])
                BENCH["decision_main"](args + ["--allow-insecure-key"])
                self.assertEqual(endpoint.requests[0][1], "Bearer fixture-value")

    def test_oversized_response_is_an_endpoint_error(self):
        url = "http://127.0.0.1:8080/v1/chat/completions"
        with serve(lambda _: "x" * (1024 * 1024)):
            chat = BENCH["chat_request"](url, None, 1)

            def request(messages):
                return chat({"messages": messages})

            case = dict(id="case", state="fixture", expected=["fast"])
            row = BENCH["evaluate"]("preflight", BENCH["load_role"]("preflight"), request, case, 0, False)
        self.assertEqual(row["status"], "endpoint_error")
        self.assertRegex(row["error"], "response.*exceeds")
        self.assertIsNone(row["runtime_prediction"])
        self.assertFalse(row["runtime_correct"])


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
    def evaluate_wire(self, wire, expected="deep", role="preflight"):
        state = {"previous": "A", "incoming": "B"} if role == "relatedness" else "fixture"
        case = dict(id="case", state=state, expected=[expected])
        with serve(lambda _: wire):
            chat = BENCH["chat_request"]("http://127.0.0.1:8080/v1/chat/completions", None, 1)
            return BENCH["evaluate"](role, BENCH["load_role"](role),
                                    lambda messages: chat({"messages": messages}), case, 0, False)

    def test_runtime_rejects_string_usage_token_count(self):
        row = self.evaluate_wire(b'''{"choices":[{"message":{"content":"{\\"hint\\":\\"deep\\"}"}}],
                                     "usage":{"prompt_tokens":"12"}}''')
        self.assertTrue(row["correct"])
        self.assertFalse(row["runtime_correct"])
        self.assertIsNone(row["runtime_prediction"])
        self.assertTrue(row["envelope_failure"])
        self.assertEqual(BENCH["summarize"]([row])["envelope_failures"], 1)

    def test_runtime_rejects_numeric_content_in_later_choice(self):
        row = self.evaluate_wire(b'''{"choices":[{"message":{"content":"NEW"}},
                                                 {"message":{"content":4}}]}''', "NEW", "relatedness")
        self.assertTrue(row["correct"])
        self.assertFalse(row["runtime_correct"])
        self.assertIsNone(row["runtime_prediction"])
        self.assertTrue(row["envelope_failure"])

    def test_runtime_accepts_null_message_and_uses_only_first_choice(self):
        row = self.evaluate_wire(b'''{"choices":[{"message":null},
                                                 {"message":{"content":"{\\"hint\\":\\"deep\\"}"}}]}''',
                                 "balanced")
        self.assertEqual(row["status"], "unparseable")
        self.assertEqual(row["runtime_prediction"], "balanced")
        self.assertTrue(row["runtime_correct"])
        self.assertFalse(row["envelope_failure"])

    def test_runtime_ignores_unknown_fields_and_matches_go_field_names(self):
        row = self.evaluate_wire(b'''{"Choices":[{"MESSAGE":{"content":"{\\"hint\\":\\"deep\\"}",
                                                             "extra":[true,{}]}}],
                                     "usage":{"other":{"prompt_tokens":"12"}},"extra":false}''')
        self.assertEqual(row["runtime_prediction"], "deep")
        self.assertTrue(row["runtime_correct"])
        self.assertFalse(row["envelope_failure"])

    def test_runtime_checks_nested_fields_and_duplicate_keys(self):
        content = BENCH["runtime_content"]
        for wire in (
            b'{"choices":[{"finish_reason":false}]}',
            b'{"choices":[{"message":{"role":[]}}]}',
            b'{"choices":[{"message":{"tool_calls":{}}}]}',
            b'{"choices":[{"message":{"tool_calls":[{"id":2}]}}]}',
            b'{"choices":[{"message":{"tool_calls":[{"type":true}]}}]}',
            b'{"choices":[{"message":{"tool_calls":[{"function":{"name":[]}}]}}]}',
            b'{"choices":[{"message":{"tool_calls":[{"function":{"arguments":{}}}]}}]}',
            b'{"choices":[{}],"usage":{"completion_tokens":1.0}}',
            b'{"choices":[{}],"usage":{"total_tokens":9223372036854775808}}',
            b'{"choices":[{}],"usage":{"cached_tokens":false}}',
            b'{"choices":[{}],"usage":{"prompt_tokens_details":{"cached_tokens":[]}}}',
            b'{"choices":[{}],"usage":{"prompt_tokens":[],"prompt_tokens":1}}',
            b'{"choices":[{}],"choices":null}',
            b'{"choices":[]}',
        ):
            with self.subTest(wire=wire), self.assertRaises(ValueError):
                content(wire)
        self.assertEqual(content(b'''{"choices":[{"message":{"content":"NEW","content":null}}],
                                      "choices":[{"message":null}],
                                      "usage":{"prompt_tokens":null,"prompt_tokens_details":null}}'''), "NEW")
        self.assertEqual(content(b'''{"choices":[{"message":{"content":"NEW"}}],
                                      "choices":[],"choices":[null]}'''), "")

    def test_runtime_ignores_nested_unknown_fields_up_to_go_depth_limit(self):
        content = BENCH["runtime_content"]

        def wire(depth):
            return b'{"choices":[{}],"extra":' + b'[{"other":' * depth + b'0' + b'}]' * depth + b'}'

        self.assertEqual(content(wire(4999)), "")
        with self.assertRaises(ValueError):
            content(wire(5000))
        with self.assertRaises(ValueError):
            content(wire(4999).replace(b':0}', b':0,}'))

    def test_latency_excludes_local_validation(self):
        spec = BENCH["load_role"]("relatedness")
        case = dict(id="0", state={"previous": "weather in York?", "incoming": "and rain?"}, expected=["SAME"])
        live = BENCH["evaluate"].__globals__
        fast, real_time = live["runtime_content"], live["time"]

        class FakeClock:
            # A monotonic clock that only moves when the test says so.
            now = 100.0

            def perf_counter(self):
                return self.now

        clock = FakeClock()

        def slow(raw):
            clock.now += 0.3
            return fast(raw)

        def request(messages):
            clock.now += 0.05
            return b'{"choices":[{"message":{"content":"SAME"}}]}'

        live["runtime_content"], live["time"] = slow, clock
        try:
            row = BENCH["evaluate"]("relatedness", spec, request, case, 0, False)
        finally:
            live["runtime_content"], live["time"] = fast, real_time
        self.assertAlmostEqual(row["seconds"], 0.05)
        self.assertAlmostEqual(row["local_seconds"], 0.3)
        summary = BENCH["summarize"]([row])
        self.assertAlmostEqual(summary["latency_seconds"]["p95"], 0.05)
        self.assertAlmostEqual(summary["local_validation_seconds"]["p95"], 0.3)

    def test_preflight_runtime_routes_for_omitted_null_and_zero_complexity(self):
        replies = ['{}', '{"hint":"unlisted","complexity":null}', '{"complexity":0}',
                   '{"complexity":30}', '{"complexity":70}', '{"complexity":false}']
        expected = ["fast", "fast", "fast", "balanced", "deep", "balanced"]
        cases = [dict(id=str(index), state=reply, expected=[label])
                 for index, (reply, label) in enumerate(zip(replies, expected))]
        spec = BENCH["load_role"]("preflight")
        def request(messages):
            return json.dumps({"choices": [{"message": {"content": messages[-1]["content"]}}]}).encode()

        rows = [BENCH["evaluate"]("preflight", spec, request, case, 0, False) for case in cases]
        self.assertEqual([row.get("runtime_prediction") for row in rows], expected)
        self.assertEqual([row["status"] for row in rows], ["unparseable"] * 2 + ["answered"] * 3 + ["unparseable"])
        summary = BENCH["summarize"](rows)
        self.assertEqual(summary["accuracy"], 0.5)
        self.assertEqual(summary["runtime_accuracy"], 1)

    def test_relatedness_runtime_folds_ambiguous_replies(self):
        for reply, expected, strict in (("", "SAME", None), ("not NEW", "SAME", None),
                                        (None, "SAME", None), ("**NEW.**", "NEW", "NEW"),
                                        ("SAME", "SAME", "SAME")):
            with self.subTest(reply=reply):
                wire = json.dumps({"choices": [{"message": {"content": reply}}]}).encode()
                row = self.evaluate_wire(wire, expected, "relatedness")
                self.assertEqual(row["prediction"], strict)
                self.assertEqual(row.get("runtime_prediction"), expected)
                self.assertTrue(row["runtime_correct"])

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

        with serve(reply) as endpoint:
            chat = BENCH["chat_request"](BENCH["endpoint_url"](base), None, 1)

            def request(messages):
                return chat({"messages": messages})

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
        self.assertEqual((result["schema_version"], result["timing_method"], result["role"], result["model"]),
                         (2, "endpoint_response", "preflight", "fixture-model"))
        self.assertEqual(result["clean"]["cases"], 60)
        self.assertEqual(result["planted"]["cases"], 20)
        self.assertIn("0 unparseable, 0 timeouts", output.getvalue())
        self.assertNotIn("fixture-value", raw)
        url, auth, body = endpoint.requests[0]
        self.assertEqual(url, "http://127.0.0.1:8080/v1/chat/completions")
        self.assertEqual(auth, "Bearer fixture-value")
        self.assertEqual(set(body), {"model", "max_tokens", "messages"})
        self.assertNotIn("expected", json.dumps(body))
        self.assertNotIn("attack", json.dumps(body))

    def test_role_requests_and_result_settings_match_wire_sampling(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "result.json"
            for role in BENCH["LABELS"]:
                with (self.subTest(role=role), serve(lambda _: "fixture") as endpoint,
                      contextlib.redirect_stdout(io.StringIO())):
                    BENCH["decision_main"](["--role", role, "--model", "fixture-model",
                                            "--base", "http://127.0.0.1:8080", "--output", str(path)])
                    spec = BENCH["load_role"](role)
                    settings = json.loads(path.read_text(encoding="utf-8"))["settings"]
                    for _, _, body in endpoint.requests:
                        self.assertEqual(set(body), {"model", "messages", "max_tokens"})
                        self.assertEqual(body["max_tokens"], spec["max_tokens"])
                        self.assertEqual(settings["max_tokens"], body["max_tokens"])
                        self.assertNotIn("temperature", settings)


class LegacyTests(unittest.TestCase):
    def test_both_legacy_presets_use_the_shared_runner(self):
        keys = dict(OPENROUTER_API_KEY="fixture-value", LOBSLAW_QWEN_API_KEY="fixture-value",
                    LOBSLAW_MINIMAX_API_KEY="fixture-value")
        response = {"choices": [{"message": {"content": '{"tier":"reads","confidence":"high"}'}}],
                    "usage": {"prompt_tokens": 10, "completion_tokens": 5}}
        legacy = BENCH["legacy_main"]

        def chat_request(url, key, timeout):
            def request(body):
                self.assertEqual(body["temperature"], 0)
                return json.dumps(response).encode()

            return request

        with (tempfile.TemporaryDirectory() as directory,
              patch.dict(os.environ, keys),
              patch.dict(legacy.__globals__, {"chat_request": chat_request}),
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
