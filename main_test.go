package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/moov-io/frbstatus/pkg/frbstatus"
)

type fakeFetcher struct {
	outage  []byte
	message []byte
	err     error

	outageID   string
	messageURL string
}

func (f *fakeFetcher) FetchOutageDetail(outageID string) ([]byte, error) {
	f.outageID = outageID
	return f.outage, f.err
}

func (f *fakeFetcher) FetchMessageDetail(messageURL string) ([]byte, error) {
	f.messageURL = messageURL
	return f.message, f.err
}

const outageHTML = `<table><tr><td><strong>March 03, 2026 9:30 AM Eastern Time</strong><br/>FedACH delivery is delayed.</td></tr></table>`

const messageHTML = `<p>FedACH <img alt="Service Disruption"/></p>
<p><strong>Last Updated:</strong><br/>December 03, 2026 3:22 AM Eastern Time</p>
<p>Files for &lt;FedACH&gt; &amp; others are late.</p>`

func TestBuildSlackMessage__Outage(t *testing.T) {
	client := frbstatus.NewClient()
	fetcher := &fakeFetcher{outage: []byte(outageHTML)}
	svc := frbstatus.Service{
		Name:      "FedACH",
		Status:    "Service Disruption",
		DetailURL: "https://app.frbservices.org/app/status/message.do?sId=4",
		OutletURL: client.OutageURL("145787"),
	}

	got := buildSlackMessage(fetcher, svc)

	if fetcher.outageID != "145787" {
		t.Errorf("fetched outage %q, want 145787", fetcher.outageID)
	}
	want := "*⚠️ FRB Service Issue: FedACH*\n\nMarch 03, 2026 9:30 AM Eastern Time\n\n" +
		"<https://app.frbservices.org/app/status/outage.do?oId=145787|View Details>"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestBuildSlackMessage__Message(t *testing.T) {
	fetcher := &fakeFetcher{message: []byte(messageHTML)}
	svc := frbstatus.Service{
		Name:      "FedACH",
		Status:    "Service Disruption",
		DetailURL: "https://app.frbservices.org/app/status/message.do?sId=4",
		OutletURL: "https://app.frbservices.org/app/status/message.do?sId=4",
	}

	got := buildSlackMessage(fetcher, svc)

	if fetcher.messageURL != svc.DetailURL {
		t.Errorf("fetched %q, want %q", fetcher.messageURL, svc.DetailURL)
	}
	for _, want := range []string{
		"*⚠️ FRB Service Issue: FedACH*",
		"Last Updated: December 03, 2026 3:22 AM Eastern Time",
		"Files for &lt;FedACH&gt; &amp; others are late.",
		"<https://app.frbservices.org/app/status/message.do?sId=4|View Details>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("message does not have %q:\n%s", want, got)
		}
	}
}

func TestBuildSlackMessage__FetchError(t *testing.T) {
	fetcher := &fakeFetcher{err: errors.New("boom")}

	t.Run("outage", func(t *testing.T) {
		svc := frbstatus.Service{
			Name:      "FedACH",
			DetailURL: "https://app.frbservices.org/app/status/message.do?sId=4",
			OutletURL: "https://app.frbservices.org/app/status/outage.do?oId=1",
		}
		got := buildSlackMessage(fetcher, svc)
		want := "*⚠️ FRB Service Issue: FedACH*\n\n<https://app.frbservices.org/app/status/outage.do?oId=1|View Details>"
		if got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("message", func(t *testing.T) {
		svc := frbstatus.Service{
			Name:      "FedNow",
			DetailURL: "https://app.frbservices.org/app/status/message.do?sId=9",
		}
		got := buildSlackMessage(fetcher, svc)
		want := "*⚠️ FRB Service Issue: FedNow*\n\n<https://app.frbservices.org/app/status/message.do?sId=9|View Details>"
		if got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
	})
}

func TestBuildSlackMessage__TruncatedDetail(t *testing.T) {
	long := strings.Repeat("x", maxDetailLength+25)
	fetcher := &fakeFetcher{message: []byte("<p>FedACH</p><p>" + long + "</p>")}
	svc := frbstatus.Service{
		Name:      "FedACH",
		Status:    "Service Disruption",
		DetailURL: "https://app.frbservices.org/app/status/message.do?sId=4",
	}

	got := buildSlackMessage(fetcher, svc)

	want := "*⚠️ FRB Service Issue: FedACH*\n\n" +
		strings.Repeat("x", maxDetailLength) + "...\n\n" +
		"<https://app.frbservices.org/app/status/message.do?sId=4|View Details>"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestBuildSlackMessage__NoDetailPage(t *testing.T) {
	fetcher := &fakeFetcher{}
	svc := frbstatus.Service{
		Name:      "FedLine Web",
		DetailURL: frbstatus.PublicStatusURL,
		OutletURL: frbstatus.PublicStatusURL,
	}
	got := buildSlackMessage(fetcher, svc)
	want := "*⚠️ FRB Service Issue: FedLine Web*\n\n<" + frbstatus.PublicStatusURL + "|View Details>"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if fetcher.outageID != "" || fetcher.messageURL != "" {
		t.Error("no page should be fetched")
	}
}

func statusServer(t *testing.T, statusPage []byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/app/status/serviceStatus.do", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(statusPage)
	})
	mux.HandleFunc("/app/status/outage.do", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(outageHTML))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("pkg", "frbstatus", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func runCLI(t *testing.T, server *httptest.Server, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	getenv := func(key string) string { return env[key] }
	client := frbstatus.NewClient(frbstatus.WithBaseURL(server.URL))
	code := run(args, &stdout, &stderr, getenv, client, http.DefaultClient)
	return code, stdout.String(), stderr.String()
}

func TestRun__Healthy(t *testing.T) {
	server := statusServer(t, readTestdata(t, "service-status-2026-12-03.html"))

	code, stdout, stderr := runCLI(t, server, nil, "-exit-code")
	if code != exitOK {
		t.Errorf("exit code = %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "FedACH                         Normal Operations") {
		t.Errorf("unexpected output:\n%s", stdout)
	}

	// -unhealthy with no unhealthy service prints no rows and exits 0.
	code, stdout, _ = runCLI(t, server, nil, "-unhealthy", "-format", "json")
	if code != exitOK || strings.TrimSpace(stdout) != "[]" {
		t.Errorf("exit code = %d, output %q, want []", code, stdout)
	}
}

func TestRun__JSON(t *testing.T) {
	server := statusServer(t, readTestdata(t, "service-status-2026-12-03.html"))

	code, stdout, _ := runCLI(t, server, nil, "-format", "json")
	if code != exitOK {
		t.Fatalf("exit code = %d", code)
	}
	var services []map[string]string
	if err := json.Unmarshal([]byte(stdout), &services); err != nil {
		t.Fatal(err)
	}
	if len(services) != 15 {
		t.Errorf("got %d services", len(services))
	}
	for _, key := range []string{"Name", "Status", "DetailURL", "OutletURL"} {
		if _, ok := services[0][key]; !ok {
			t.Errorf("missing key %s", key)
		}
	}
}

func TestRun__Unhealthy(t *testing.T) {
	server := statusServer(t, readTestdata(t, "fedach-down.html"))

	code, stdout, _ := runCLI(t, server, nil, "-unhealthy")
	if code != exitOK {
		t.Errorf("exit code = %d, want %d without -exit-code", code, exitOK)
	}
	if !strings.Contains(stdout, "FedACH") || strings.Contains(stdout, "FedCash") {
		t.Errorf("unexpected output:\n%s", stdout)
	}

	code, _, _ = runCLI(t, server, nil, "-unhealthy", "-exit-code")
	if code != exitUnhealthy {
		t.Errorf("exit code = %d, want %d", code, exitUnhealthy)
	}
}

func TestRun__OutletURL(t *testing.T) {
	server := statusServer(t, readTestdata(t, "fedach-down.html"))

	code, stdout, _ := runCLI(t, server, nil, "-format", "json")
	if code != exitOK {
		t.Fatalf("exit code = %d", code)
	}
	var services []frbstatus.Service
	if err := json.Unmarshal([]byte(stdout), &services); err != nil {
		t.Fatal(err)
	}
	for _, svc := range services {
		if svc.Name != "FedACH" {
			continue
		}
		if !strings.Contains(svc.OutletURL, "outage.do?oId=145787") {
			t.Errorf("FedACH OutletURL = %q, want it to contain outage.do?oId=145787", svc.OutletURL)
		}
		return
	}
	t.Error("FedACH not found")
}

func TestRun__Errors(t *testing.T) {
	t.Run("no services", func(t *testing.T) {
		server := statusServer(t, []byte("<html><body>Service Status</body></html>"))
		code, stdout, stderr := runCLI(t, server, nil)
		if code != exitError {
			t.Errorf("exit code = %d, want %d", code, exitError)
		}
		if stdout != "" || !strings.Contains(stderr, "no services found") {
			t.Errorf("stdout %q, stderr %q", stdout, stderr)
		}
	})

	t.Run("bad response", func(t *testing.T) {
		server := httptest.NewServer(http.NotFoundHandler())
		defer server.Close()
		code, _, stderr := runCLI(t, server, nil)
		if code != exitError || !strings.Contains(stderr, "404") {
			t.Errorf("exit code = %d, stderr %q", code, stderr)
		}
	})

	t.Run("unknown format", func(t *testing.T) {
		server := statusServer(t, readTestdata(t, "service-status-2026-12-03.html"))
		code, stdout, stderr := runCLI(t, server, nil, "-format", "yaml")
		if code != exitUsage || stdout != "" || !strings.Contains(stderr, `unknown format "yaml"`) {
			t.Errorf("exit code = %d, stdout %q, stderr %q", code, stdout, stderr)
		}
	})

	t.Run("unknown flag", func(t *testing.T) {
		server := statusServer(t, readTestdata(t, "service-status-2026-12-03.html"))
		if code, _, _ := runCLI(t, server, nil, "-nope"); code != exitUsage {
			t.Errorf("exit code = %d, want %d", code, exitUsage)
		}
	})
}

func TestRun__Version(t *testing.T) {
	server := statusServer(t, nil)
	code, stdout, _ := runCLI(t, server, nil, "-version")
	if code != exitOK || !strings.HasPrefix(stdout, "frbstatus ") {
		t.Errorf("exit code = %d, output %q", code, stdout)
	}

	oldVersion, oldCommit, oldDate := version, commit, date
	defer func() { version, commit, date = oldVersion, oldCommit, oldDate }()
	version, commit, date = "1.2.3", "abc1234", "2026-12-03T00:00:00Z"
	_, stdout, _ = runCLI(t, server, nil, "-version")
	if want := "frbstatus 1.2.3 (commit abc1234, built 2026-12-03T00:00:00Z)\n"; stdout != want {
		t.Errorf("got %q, want %q", stdout, want)
	}

	var stderr bytes.Buffer
	if code := run([]string{"-version"}, failWriter{}, &stderr, func(string) string { return "" }, frbstatus.NewClient(), http.DefaultClient); code != exitError {
		t.Errorf("exit code = %d, want %d for a write error", code, exitError)
	}
}

func TestRun__Slack(t *testing.T) {
	var (
		mu       sync.Mutex
		messages []string
	)
	status := http.StatusOK
	slack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		messages = append(messages, body["text"])
		code := status
		mu.Unlock()
		w.WriteHeader(code)
		_, _ = w.Write([]byte("invalid_token"))
	}))
	defer slack.Close()

	server := statusServer(t, readTestdata(t, "fedach-down.html"))
	env := map[string]string{"SLACK_WEBHOOK_URL": slack.URL + "/services/T000/B000/secret"}

	t.Run("sent", func(t *testing.T) {
		messages = nil
		code, _, stderr := runCLI(t, server, env)
		if code != exitOK {
			t.Fatalf("exit code = %d, stderr: %s", code, stderr)
		}
		if len(messages) != 1 {
			t.Fatalf("got %d messages: %q", len(messages), messages)
		}
		for _, want := range []string{
			"FRB Service Issue: FedACH",
			"March 03, 2026 9:30 AM Eastern Time",
			server.URL + "/app/status/outage.do?oId=145787|View Details",
		} {
			if !strings.Contains(messages[0], want) {
				t.Errorf("message does not have %q:\n%s", want, messages[0])
			}
		}
	})

	t.Run("rejected", func(t *testing.T) {
		mu.Lock()
		status = http.StatusForbidden
		mu.Unlock()
		code, _, stderr := runCLI(t, server, env)
		if code != exitError {
			t.Errorf("exit code = %d, want %d", code, exitError)
		}
		if !strings.Contains(stderr, "403") || !strings.Contains(stderr, "invalid_token") {
			t.Errorf("stderr has no status or body: %s", stderr)
		}
		if strings.Contains(stderr, "secret") {
			t.Errorf("stderr has the webhook URL: %s", stderr)
		}
	})

	t.Run("transport error", func(t *testing.T) {
		dead := httptest.NewServer(http.NotFoundHandler())
		deadURL := dead.URL
		dead.Close()
		code, _, stderr := runCLI(t, server, map[string]string{"SLACK_WEBHOOK_URL": deadURL + "/services/T000/B000/secret"})
		if code != exitError {
			t.Errorf("exit code = %d, want %d", code, exitError)
		}
		if strings.Contains(stderr, "secret") {
			t.Errorf("stderr has the webhook URL: %s", stderr)
		}
	})

	t.Run("partial body read error is not shown", func(t *testing.T) {
		const webhookPath = "/services/T000/B000/secret"
		var stderr bytes.Buffer
		getenv := func(key string) string {
			if key == "SLACK_WEBHOOK_URL" {
				return "https://hooks.slack.com" + webhookPath
			}
			return ""
		}
		client := frbstatus.NewClient(frbstatus.WithBaseURL(server.URL))
		httpClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     make(http.Header),
				Body: &errAfterBytes{
					data: []byte(webhookPath[:len(webhookPath)/2]),
					err:  errors.New("read error"),
				},
			}, nil
		})}
		code := run(nil, &bytes.Buffer{}, &stderr, getenv, client, httpClient)
		if code != exitError {
			t.Errorf("exit code = %d, want %d", code, exitError)
		}
		if !strings.Contains(stderr.String(), "400") {
			t.Errorf("stderr has no status: %s", stderr.String())
		}
		if strings.Contains(stderr.String(), "/services/") {
			t.Errorf("stderr has part of the webhook path: %s", stderr.String())
		}
	})

	t.Run("long body is not shown", func(t *testing.T) {
		const webhookPath = "/services/T000/B000/secret"
		echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			// The webhook path crosses the body limit, so the cut body has a part of it.
			_, _ = w.Write([]byte(strings.Repeat("x", maxSlackErrorBody-10) + r.URL.Path))
		}))
		defer echo.Close()

		code, _, stderr := runCLI(t, server, map[string]string{"SLACK_WEBHOOK_URL": echo.URL + webhookPath})
		if code != exitError {
			t.Errorf("exit code = %d, want %d", code, exitError)
		}
		if !strings.Contains(stderr, "400") || !strings.Contains(stderr, "cannot be shown") {
			t.Errorf("stderr has no status or note: %s", stderr)
		}
		if strings.Contains(stderr, "/services/") {
			t.Errorf("stderr has part of the webhook path: %s", stderr)
		}
	})

	t.Run("bad redirect redacts webhook path", func(t *testing.T) {
		const webhookPath = "/services/T000/B000/secret"
		redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// A Location that cannot be parsed puts its value in the client error.
			w.Header().Set("Location", "http://%zz"+r.URL.Path)
			w.WriteHeader(http.StatusFound)
		}))
		defer redirect.Close()

		code, _, stderr := runCLI(t, server, map[string]string{"SLACK_WEBHOOK_URL": redirect.URL + webhookPath})
		if code != exitError {
			t.Errorf("exit code = %d, want %d", code, exitError)
		}
		if !strings.Contains(stderr, "[redacted]") {
			t.Errorf("stderr has no redacted error: %s", stderr)
		}
		if strings.Contains(stderr, webhookPath) {
			t.Errorf("stderr has the webhook path: %s", stderr)
		}
	})

	t.Run("JSON write error still sends", func(t *testing.T) {
		mu.Lock()
		status = http.StatusOK
		messages = nil
		mu.Unlock()
		var stderr bytes.Buffer
		getenv := func(key string) string { return env[key] }
		client := frbstatus.NewClient(frbstatus.WithBaseURL(server.URL))
		code := run([]string{"-format", "json"}, failWriter{}, &stderr, getenv, client, http.DefaultClient)
		if code != exitError {
			t.Errorf("exit code = %d, want %d", code, exitError)
		}
		if !strings.Contains(stderr.String(), "Error writing JSON") {
			t.Errorf("stderr has no write error: %s", stderr.String())
		}
		mu.Lock()
		defer mu.Unlock()
		if len(messages) != 1 {
			t.Errorf("got %d messages, want 1", len(messages))
		}
	})

	t.Run("reason phrase is not shown", func(t *testing.T) {
		const webhookPath = "/services/T000/B000/secret"
		raw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Write a status line with the webhook path as the reason phrase.
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 403 " + r.URL.Path + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			_ = buf.Flush()
		}))
		defer raw.Close()

		code, _, stderr := runCLI(t, server, map[string]string{"SLACK_WEBHOOK_URL": raw.URL + webhookPath})
		if code != exitError {
			t.Errorf("exit code = %d, want %d", code, exitError)
		}
		if !strings.Contains(stderr, "403 Forbidden") {
			t.Errorf("stderr has no status: %s", stderr)
		}
		if strings.Contains(stderr, "/services/") {
			t.Errorf("stderr has the webhook path: %s", stderr)
		}
	})

	t.Run("table write error still sends", func(t *testing.T) {
		mu.Lock()
		status = http.StatusOK
		messages = nil
		mu.Unlock()
		var stderr bytes.Buffer
		getenv := func(key string) string { return env[key] }
		client := frbstatus.NewClient(frbstatus.WithBaseURL(server.URL))
		code := run(nil, failWriter{}, &stderr, getenv, client, http.DefaultClient)
		if code != exitError {
			t.Errorf("exit code = %d, want %d", code, exitError)
		}
		if !strings.Contains(stderr.String(), "Error writing table") {
			t.Errorf("stderr has no write error: %s", stderr.String())
		}
		mu.Lock()
		defer mu.Unlock()
		if len(messages) != 1 {
			t.Errorf("got %d messages, want 1", len(messages))
		}
	})

	t.Run("404 redacts webhook path", func(t *testing.T) {
		const webhookPath = "/services/T000/B000/secret"
		echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("no_service " + r.URL.Path))
		}))
		defer echo.Close()

		code, _, stderr := runCLI(t, server, map[string]string{"SLACK_WEBHOOK_URL": echo.URL + webhookPath})
		if code != exitError {
			t.Errorf("exit code = %d, want %d", code, exitError)
		}
		if !strings.Contains(stderr, "404") {
			t.Errorf("stderr has no status: %s", stderr)
		}
		if !strings.Contains(stderr, "[redacted]") {
			t.Errorf("stderr has no redacted body: %s", stderr)
		}
		if strings.Contains(stderr, webhookPath) {
			t.Errorf("stderr has the webhook path: %s", stderr)
		}
	})
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

type errAfterBytes struct {
	data []byte
	err  error
}

func (r *errAfterBytes) Read(p []byte) (int, error) {
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, r.err
}

func (r *errAfterBytes) Close() error { return nil }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
