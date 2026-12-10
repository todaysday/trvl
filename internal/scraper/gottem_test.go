package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/safeexec"
)

func TestGottemFixtureProcess(t *testing.T) {
	mode := os.Getenv("SCRAPER_FIXTURE_MODE")
	if mode == "" {
		return
	}
	args := os.Args
	for i, arg := range args {
		if arg == "--" {
			args = args[i+1:]
			break
		}
	}
	target := "https://www.example.com/"
	for i, arg := range args {
		if arg == "fetch" && i+1 < len(args) {
			target = args[i+1]
		}
	}
	if mode == "hang" {
		for {
			time.Sleep(time.Second)
		}
	}
	if mode == "large" {
		_, _ = os.Stdout.WriteString(strings.Repeat("x", 2<<20))
		for {
			time.Sleep(time.Second)
		}
	}
	if mode == "invalid" {
		fmt.Print("not-json secret-from-provider")
		os.Exit(1)
	}
	if mode == "bad-version" {
		fmt.Print(`{"schema_version":2,"ok":false,"attempts":[],"error":{"code":"quota_unknown","message":"secret"}}`)
		os.Exit(1)
	}
	if mode == "missing-ok" {
		fmt.Print(`{"schema_version":1,"attempts":[],"error":{"code":"quota_unknown","message":"secret"}}`)
		os.Exit(1)
	}
	if mode == "wait" {
		release := os.Getenv("SCRAPER_FIXTURE_RELEASE")
		for {
			if _, err := os.Stat(release); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	status := 200
	content := "[]"
	if mode == "inspect" {
		b, _ := json.Marshal(map[string]any{
			"args":          args,
			"provider_key":  os.Getenv("SCRAPER_PROVIDER_KEY"),
			"github_secret": os.Getenv("GITHUB_CLIENT_SECRET"),
			"jwt_key":       os.Getenv("JWT_SIGNING_KEY"),
			"unrelated":     os.Getenv("UNRELATED_SECRET"),
		})
		content = string(b)
	}
	report := Report{SchemaVersion: 1, OK: true, URL: target, Route: "fixture.http", Provider: "fixture",
		HTTPStatus: &status, ContentType: "application/json", Content: &content,
		Attempts: []Attempt{{Route: "fixture.http", Provider: "fixture", Status: "ok", Dispatched: true, CostMilli: 1}}}
	if mode == "quota_unknown" || mode == "access_denied" {
		report.OK, report.Content, report.Error = false, nil, &Diagnostic{Code: mode, Message: "untrusted provider body secret"}
		report.Attempts = []Attempt{
			{Route: "fixture.missing", Status: "not_configured"},
			{Route: "fixture.http", Status: mode, Dispatched: mode == "access_denied", Error: report.Error},
		}
		fmt.Fprintln(os.Stderr, "raw stderr contains provider-key=do-not-log")
		b, _ := json.Marshal(report)
		fmt.Println(string(b))
		os.Exit(1)
	}
	b, _ := json.Marshal(report)
	fmt.Println(string(b))
	if mode == "success-exit1" {
		os.Exit(1)
	}
	os.Exit(0)
}

func fixtureClient(t *testing.T, mode string) *Client {
	t.Helper()
	t.Setenv("SCRAPER_FIXTURE_MODE", mode)
	c, err := New(Config{
		Binary: os.Args[0], AllowedHosts: []string{"www.example.com"},
		EnvFrom: []string{"SCRAPER_FIXTURE_MODE", "SCRAPER_FIXTURE_RELEASE", "SCRAPER_PROVIDER_KEY"},
		Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	c.command = func(ctx context.Context, _ string, args []string) (*exec.Cmd, context.CancelFunc) {
		cmd, _, cancel := safeexec.Command(ctx, 3*time.Second, os.Args[0],
			append([]string{"-test.run=^TestGottemFixtureProcess$", "--"}, args...)...)
		return cmd, cancel
	}
	return c
}

func errorCode(err error) string {
	var typed *Error
	if errors.As(err, &typed) {
		return typed.Code
	}
	return ""
}

func TestFetchUsesFreeOnlyContractAndNamedEnvironment(t *testing.T) {
	c := fixtureClient(t, "inspect")
	t.Setenv("SCRAPER_PROVIDER_KEY", "fixture-provider-key")
	t.Setenv("GITHUB_CLIENT_SECRET", "gateway-secret")
	t.Setenv("JWT_SIGNING_KEY", "jwt-secret")
	t.Setenv("UNRELATED_SECRET", "unrelated-secret")
	c.config.RoutesConfig = filepath.Join(t.TempDir(), "routes.toml")
	c.config.Routes = []string{"fixture.second", "fixture.first"}
	target := "https://www.example.com/path?q=%24HOME%3Bfalse"
	report, err := c.Fetch(context.Background(), Request{URL: target, Expect: "json"})
	if err != nil || !report.OK {
		t.Fatalf("fetch: %v", err)
	}
	var inspect struct {
		Args   []string `json:"args"`
		Key    string   `json:"provider_key"`
		Github string   `json:"github_secret"`
		JWT    string   `json:"jwt_key"`
		Other  string   `json:"unrelated"`
	}
	if err := json.Unmarshal([]byte(*report.Content), &inspect); err != nil {
		t.Fatal(err)
	}
	if inspect.Key != "fixture-provider-key" || inspect.Github != "" || inspect.JWT != "" || inspect.Other != "" {
		t.Fatal("environment allowlist was not respected")
	}
	joined := strings.Join(inspect.Args, "|")
	for _, required := range []string{
		"--config|" + c.config.RoutesConfig, "fetch|" + target + "|--free-only",
		"--quota-config|/data/gottem/quotas.toml", "--quota-state|/data/gottem/quota-state.json",
		"--allow-host|www.example.com", "--max-response-bytes|4194304",
		"--max-attempts|6", "--expect|json", "--routes|fixture.second,fixture.first",
	} {
		if !strings.Contains(joined, required) {
			t.Errorf("missing contract argument %s", required)
		}
	}
	for _, forbidden := range []string{"--remote", "--api-key", "--allow-paid", "--mode", "fixture-provider-key"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("unexpected argument %s", forbidden)
		}
	}
}

func TestFailureRetainsAttemptsAndDoesNotLeakStderr(t *testing.T) {
	for _, mode := range []string{"quota_unknown", "access_denied"} {
		t.Run(mode, func(t *testing.T) {
			c := fixtureClient(t, mode)
			report, err := c.Fetch(context.Background(), Request{URL: "https://www.example.com/", Expect: "json"})
			if report.OK || errorCode(err) != mode || len(report.Attempts) != 2 {
				t.Fatalf("lost failure report: code=%s attempts=%d", errorCode(err), len(report.Attempts))
			}
			if report.Attempts[0].Status != "not_configured" || report.Attempts[1].Status != mode {
				t.Fatal("attempt order changed")
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "do-not-log") {
				t.Fatal("untrusted process diagnostics leaked into error")
			}
		})
	}
}

func TestEmptyJSONSuccessAndInvalidEnvelopes(t *testing.T) {
	c := fixtureClient(t, "empty")
	r, err := c.Fetch(context.Background(), Request{URL: "https://www.example.com/", Expect: "json"})
	if err != nil || r.Content == nil || *r.Content != "[]" {
		t.Fatalf("valid empty source JSON rejected: %v", err)
	}
	for _, mode := range []string{"invalid", "bad-version", "missing-ok", "success-exit1"} {
		t.Run(mode, func(t *testing.T) {
			c := fixtureClient(t, mode)
			_, err := c.Fetch(context.Background(), Request{URL: "https://www.example.com/"})
			want := "invalid_response"
			if mode == "success-exit1" {
				want = "process_error"
			}
			if errorCode(err) != want {
				t.Fatalf("unexpected error %v", err)
			}
		})
	}
}

func TestRejectsTargetsBeforeStartingAProcess(t *testing.T) {
	c := fixtureClient(t, "empty")
	var starts atomic.Int32
	original := c.command
	c.command = func(ctx context.Context, binary string, args []string) (*exec.Cmd, context.CancelFunc) {
		starts.Add(1)
		return original(ctx, binary, args)
	}
	for _, target := range []string{
		"file:///etc/passwd", "ftp://www.example.com/", "http://127.0.0.1/", "http://127.1/",
		"http://2130706433/", "http://[::1]/", "http://10.0.0.1/", "http://192.168.0.1/",
		"https://user:secret@www.example.com/", "https://www.example.com:8443/",
		"https://www.example.com.evil.example/", "https://www.example.com./",
		"https://www.example.com/?access_token=secret", "https://www.example.com/?sid=secret",
		"https://localhost/", "https://metadata.google.internal/",
	} {
		if _, err := c.Fetch(context.Background(), Request{URL: target}); errorCode(err) != "invalid_input" {
			t.Errorf("accepted target %s", target)
		}
	}
	c.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("169.254.169.254")}, nil
	}
	if _, err := c.Fetch(context.Background(), Request{URL: "https://www.example.com/"}); errorCode(err) != "access_denied" {
		t.Fatal("nonpublic DNS answer accepted")
	}
	if starts.Load() != 0 {
		t.Fatal("invalid target reached subprocess")
	}
}

func TestTimeoutAndOversizedOutputTerminateHelper(t *testing.T) {
	for _, mode := range []string{"hang", "large"} {
		t.Run(mode, func(t *testing.T) {
			c := fixtureClient(t, mode)
			c.config.MaxResponseBytes = 1024
			ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			defer cancel()
			started := time.Now()
			_, err := c.Fetch(ctx, Request{URL: "https://www.example.com/"})
			want := "response_too_large"
			if mode == "hang" {
				want = "timeout"
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("deadline cause lost")
				}
			}
			if errorCode(err) != want {
				t.Fatalf("unexpected error: %v", err)
			}
			if time.Since(started) > 2*time.Second {
				t.Fatal("helper was not reaped promptly")
			}
		})
	}
}

func TestFourProcessLimitIsSharedAndQueueCancellationDoesNotSpawn(t *testing.T) {
	first := fixtureClient(t, "wait")
	second := fixtureClient(t, "wait")
	release := filepath.Join(t.TempDir(), "release")
	t.Setenv("SCRAPER_FIXTURE_RELEASE", release)
	var starts atomic.Int32
	for _, client := range []*Client{first, second} {
		original := client.command
		client.command = func(ctx context.Context, binary string, args []string) (*exec.Cmd, context.CancelFunc) {
			starts.Add(1)
			return original(ctx, binary, args)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			client := first
			if i%2 != 0 {
				client = second
			}
			_, err := client.Fetch(context.Background(), Request{URL: "https://www.example.com/"})
			errs <- err
		}(i)
	}
	until := time.Now().Add(time.Second)
	for starts.Load() < 4 && time.Now().Before(until) {
		time.Sleep(5 * time.Millisecond)
	}
	if starts.Load() != 4 {
		t.Fatalf("wrong active process count: %d", starts.Load())
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	_, err := first.Fetch(waitCtx, Request{URL: "https://www.example.com/"})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || starts.Load() != 4 {
		t.Fatal("cancelled queue entry spawned a process or limit exceeded")
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("queued fetch failed: %v", err)
		}
	}
	if starts.Load() != 8 {
		t.Fatal("queued fetches did not finish")
	}
}

func TestConfigAndPublicAddresses(t *testing.T) {
	for _, config := range []Config{
		{}, {AllowedHosts: []string{"*.example.com"}}, {AllowedHosts: []string{"127.0.0.1"}},
		{AllowedHosts: []string{"www.example.com"}, EnvFrom: []string{"GITHUB_CLIENT_SECRET"}},
		{AllowedHosts: []string{"www.example.com"}, Routes: []string{"one", "one"}},
		{AllowedHosts: []string{"www.example.com"}, Binary: "relative/gottem"},
		{AllowedHosts: []string{"www.example.com"}, MaxResponseBytes: DefaultMaxResponseBytes + 1},
	} {
		if _, err := New(config); errorCode(err) != "invalid_config" {
			t.Fatal("invalid config accepted")
		}
	}
	for _, address := range []string{"0.0.0.0", "10.0.0.1", "100.64.0.1", "192.0.2.1", "198.18.0.1", "240.0.0.1",
		"::1", "::ffff:127.0.0.1", "fc00::1", "2001:db8::1", "2002:7f00::1", "3fff::1"} {
		if publicAddress(netip.MustParseAddr(address)) {
			t.Errorf("nonpublic address accepted: %s", address)
		}
	}
	for _, address := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if !publicAddress(netip.MustParseAddr(address)) {
			t.Errorf("public address rejected: %s", address)
		}
	}
	config := Config{AllowedHosts: []string{"www.example.com"}, Routes: []string{"first", "second"}}
	client, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	config.Routes[0] = "changed"
	if !reflect.DeepEqual(client.config.Routes, []string{"first", "second"}) {
		t.Fatal("config was not copied")
	}
}

func TestSameOriginRedirectRequiresExplicitRequest(t *testing.T) {
	for _, allow := range []bool{false, true} {
		c := fixtureClient(t, "inspect")
		report, err := c.Fetch(context.Background(), Request{URL: "https://www.example.com/path", Expect: "json", AllowSameOriginRedirect: allow})
		if err != nil {
			t.Fatal(err)
		}
		var output struct {
			Args []string `json:"args"`
		}
		if err := json.Unmarshal([]byte(*report.Content), &output); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, arg := range output.Args {
			if arg == "--allow-same-origin-redirect" {
				found = true
			}
		}
		if found != allow {
			t.Fatalf("allow=%v got flag=%v", allow, found)
		}
	}
}
