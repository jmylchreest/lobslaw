package signalcli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain doubles the test binary as a fake signal-cli: the supervisor
// starts it with signal-cli's own command line, `-d <dir> ...`.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "-d" {
		os.Exit(fakeSignalCLIMain(os.Args[2]))
	}
	os.Exit(m.Run())
}

// fakeObservation is what the fake saw from inside its confinement.
type fakeObservation struct {
	Env           []string `json:"env"`
	CanaryRead    bool     `json:"canary_read"`
	DataDirWrite  bool     `json:"data_dir_write"`
	DirectDial    bool     `json:"direct_dial"`
	ProxyResponse string   `json:"proxy_response"`
	ProxyErr      string   `json:"proxy_err"`
	// What /proc shows it: its own executable, the test's process, another's environment.
	Executable     string `json:"executable"`
	SawHostProcess bool   `json:"saw_host_process"`
	ReadEnviron    bool   `json:"read_environ"`
}

// fakeSignalCLIMain records what its sandbox lets it do into the data
// directory, then speaks JSON-RPC on stdin and stdout until EOF.
func fakeSignalCLIMain(dataDir string) int {
	obs := fakeObservation{Env: os.Environ()}
	if canary, err := os.ReadFile(filepath.Join(dataDir, "canary-path")); err == nil {
		_, err := os.ReadFile(string(canary))
		obs.CanaryRead = err == nil
	}
	obs.DataDirWrite = os.WriteFile(filepath.Join(dataDir, "written"), []byte("x"), 0o600) == nil
	if c, err := net.DialTimeout("tcp4", "192.0.2.1:443", time.Second); err == nil {
		obs.DirectDial = true
		_ = c.Close()
	}
	obs.ProxyResponse, obs.ProxyErr = connectThroughJVMProxy()
	obs.Executable, _ = os.Readlink("/proc/self/exe")
	if pid, err := os.ReadFile(filepath.Join(dataDir, "test-pid")); err == nil {
		_, err := os.Stat("/proc/" + string(pid))
		obs.SawHostProcess = err == nil
	}
	// The relay, in the same PID namespace, holds the role's secret in its environment.
	environs, _ := filepath.Glob("/proc/[0-9]*/environ")
	for _, path := range environs {
		if path != "/proc/"+strconv.Itoa(os.Getpid())+"/environ" {
			if _, err := os.ReadFile(path); err == nil {
				obs.ReadEnviron = true
			}
		}
	}
	if b, err := json.Marshal(obs); err == nil {
		_ = os.WriteFile(filepath.Join(dataDir, "observation.json"), b, 0o600)
	}

	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		reply := func(result string) {
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":%s}`+"\n", req.ID, result)
		}
		switch req.Method {
		case "version":
			reply(`{"version":"fake"}`)
		case "subscribeReceive":
			reply(`0`)
			fmt.Println(receiveFrame(testAccount, textEnvelope("from the fake")))
		default:
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"Method not implemented"}}`+"\n", req.ID)
		}
	}
	return 0
}

// connectThroughJVMProxy does what a JVM does with -Dhttps.proxyHost:
// a CONNECT with no credentials to the proxy those options name.
func connectThroughJVMProxy() (string, string) {
	var port string
	for opt := range strings.FieldsSeq(os.Getenv("JAVA_TOOL_OPTIONS")) {
		if v, ok := strings.CutPrefix(opt, "-Dhttps.proxyPort="); ok {
			port = v
		}
	}
	if port == "" {
		return "", "no proxy options"
	}
	c, err := net.DialTimeout("tcp4", "127.0.0.1:"+port, 5*time.Second)
	if err != nil {
		return "", err.Error()
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, "CONNECT chat.signal.org:443 HTTP/1.1\r\nHost: chat.signal.org:443\r\n\r\n"); err != nil {
		return "", err.Error()
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return "", err.Error()
	}
	return strings.TrimSpace(line), ""
}
