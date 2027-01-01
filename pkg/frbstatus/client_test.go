package frbstatus

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestExtractOutageID(t *testing.T) {
	tests := []struct {
		url      string
		expected string
	}{
		{
			url:      "/app/status/outage.do?oId=145787",
			expected: "145787",
		},
		{
			url:      "https://www.frbservices.org/app/status/outage.do?oId=99999",
			expected: "99999",
		},
		{
			url:      "/app/status/message.do?sId=4",
			expected: "",
		},
		{
			url:      "",
			expected: "",
		},
		{
			url:      "app/status/outage.do?other=123&oId=56789",
			expected: "56789",
		},
	}

	for _, tt := range tests {
		result := ExtractOutageID(tt.url)
		if result != tt.expected {
			t.Errorf("ExtractOutageID(%q) = %q, want %q", tt.url, result, tt.expected)
		}
	}
}

func TestParseOutageDetail(t *testing.T) {
	content, err := os.ReadFile("testdata/outage-145787.html")
	if err != nil {
		t.Fatal(err)
	}

	details := ParseOutageDetail(content)

	// Should contain multiple timestamps
	if !strings.Contains(details, "March 03, 2026 9:30 AM") {
		t.Errorf("Expected to find latest timestamp in details, got: %s", details)
	}

	// Should contain "FedACH"
	if !strings.Contains(details, "FedACH") {
		t.Errorf("Expected to find service name in details")
	}
}

func TestParseAlerts(t *testing.T) {
	content, err := os.ReadFile("testdata/fedach-down.html")
	if err != nil {
		t.Fatal(err)
	}

	alerts := ParseAlerts(content)

	if len(alerts) == 0 {
		t.Fatal("Expected alerts to be parsed")
	}

	found := false
	for _, alert := range alerts {
		if alert.ServiceName == "FedACH" && alert.OutageID == "145787" {
			found = true
			break
		}
	}

	if !found {
		t.Errorf("Expected to find FedACH alert with outage ID 145787, got: %+v", alerts)
	}
}

func TestStatusPageParsing(t *testing.T) {
	content, err := os.ReadFile("testdata/fedach-down.html")
	if err != nil {
		t.Fatal(err)
	}

	services := ParseStatusPage(content)

	fedACHFound := false
	for _, svc := range services {
		if svc.Name == "FedACH" && IsUnhealthy(svc.Status) {
			fedACHFound = true
			break
		}
	}

	if !fedACHFound {
		t.Error("Expected to find FedACH as unhealthy service")
	}
}

func TestParseStatusPage__Live(t *testing.T) {
	// service-status-2026-12-03.html is a capture of
	// https://app.frbservices.org/app/status/serviceStatus.do
	content, err := os.ReadFile("testdata/service-status-2026-12-03.html")
	if err != nil {
		t.Fatal(err)
	}

	services := ParseStatusPage(content)

	names := []string{
		"Account Services", "Central Bank", "Check 21", "Check Adjustments", "FedACH",
		"FedCash", "FedNow", "Fedwire Funds", "Fedwire Securities", "National Settlement",
		"FedLine Advantage", "FedLine Command", "FedLine Direct", "FedLine Web", "FedMail",
	}
	if len(services) != len(names) {
		t.Fatalf("got %d services, want %d: %+v", len(services), len(names), services)
	}
	for i, svc := range services {
		if svc.Name != names[i] {
			t.Errorf("services[%d].Name = %q, want %q", i, svc.Name, names[i])
		}
		if svc.Status != "Normal Operations" {
			t.Errorf("%s status = %q, want Normal Operations", svc.Name, svc.Status)
		}
		if IsUnhealthy(svc.Status) {
			t.Errorf("%s should be healthy", svc.Name)
		}
	}

	// The link is in the name cell on the current page.
	if got, want := services[4].DetailURL, "https://app.frbservices.org/app/status/message.do?sId=4"; got != want {
		t.Errorf("FedACH DetailURL = %q, want %q", got, want)
	}
	// Services with no message link use the public page.
	if got := services[0].DetailURL; got != PublicStatusURL {
		t.Errorf("Account Services DetailURL = %q, want %q", got, PublicStatusURL)
	}
}

func TestParseStatusPage__Empty(t *testing.T) {
	// The WordPress page that replaced the old page has no service table.
	pages := [][]byte{
		nil,
		[]byte("<html><body><h1>Service Status</h1><iframe src=\"x\"></iframe></body></html>"),
	}
	for _, page := range pages {
		if services := ParseStatusPage(page); len(services) != 0 {
			t.Errorf("got services from a page with no table: %+v", services)
		}
	}
}

func TestParseStatusPage__Unhealthy(t *testing.T) {
	content, err := os.ReadFile("testdata/fedach-down.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, svc := range ParseStatusPage(content) {
		if svc.Name == "FedACH" {
			if svc.Status != "Service Issue" {
				t.Errorf("FedACH status = %q, want Service Issue", svc.Status)
			}
			if !strings.Contains(svc.DetailURL, "message.do") {
				t.Errorf("FedACH DetailURL = %q, want it to contain message.do", svc.DetailURL)
			}
			if !IsUnhealthy(svc.Status) {
				t.Errorf("FedACH status %q should be unhealthy", svc.Status)
			}
			return
		}
	}
	t.Error("FedACH not found")
}

func TestParseStatusPage__Disruption(t *testing.T) {
	content, err := os.ReadFile("testdata/fedach-disruption.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, svc := range ParseStatusPage(content) {
		if svc.Name == "FedACH" {
			if svc.Status != "Service Disruption" {
				t.Errorf("FedACH status = %q, want Service Disruption", svc.Status)
			}
			if !IsUnhealthy(svc.Status) {
				t.Errorf("FedACH status %q should be unhealthy", svc.Status)
			}
			return
		}
	}
	t.Error("FedACH not found")
}

func TestIsUnhealthy(t *testing.T) {
	tests := map[string]bool{
		"Normal Operations":               false,
		"":                                false,
		"Service Issue":                   true,
		"Service Issue/Industry Alert":    true,
		"Service Disruption":              true,
		"Unknown Status That Is Not Seen": false,
	}
	for status, want := range tests {
		if got := IsUnhealthy(status); got != want {
			t.Errorf("IsUnhealthy(%q) = %v, want %v", status, got, want)
		}
	}
}

func TestParseMessageDetail(t *testing.T) {
	content, err := os.ReadFile("testdata/message-fedach-2026-12-03.html")
	if err != nil {
		t.Fatal(err)
	}

	got := ParseMessageDetail(content)
	want := "Last Updated: December 03, 2026 3:22 AM Eastern Time\n" +
		"FedACH began processing for 12/03/2026 at 03:01 ET and is operating normally."
	if got != want {
		t.Errorf("ParseMessageDetail() =\n%q\nwant\n%q", got, want)
	}
}

func TestParseMessageDetail__LineBreaks(t *testing.T) {
	// Message pages use <br> between headings and hours. Without those
	// breaks, "Standard Availability:" runs into "REPORTING CENTRAL".
	content := []byte(`<p>Central Bank <img alt="Normal Operations"/></p>
<p><strong>Last Updated:</strong><br/>December 13, 2026 3:11 PM Eastern Time</p>
<p>Central Bank Applications Standard Availability:<br/><br/>REPORTING CENTRAL<br/>Available daily, including US Bank holidays with the exception of scheduled maintenance.<br/><br/>RESERVES CENTRAL<br/>Available daily, including US Bank holidays with the exception of scheduled maintenance.</p>`)

	got := ParseMessageDetail(content)
	want := "Last Updated: December 13, 2026 3:11 PM Eastern Time\n" +
		"Central Bank Applications Standard Availability:\n\n" +
		"REPORTING CENTRAL\n" +
		"Available daily, including US Bank holidays with the exception of scheduled maintenance.\n\n" +
		"RESERVES CENTRAL\n" +
		"Available daily, including US Bank holidays with the exception of scheduled maintenance."
	if got != want {
		t.Errorf("ParseMessageDetail() =\n%q\nwant\n%q", got, want)
	}

	// Only <br> makes a line break. Newlines in the HTML source are spaces.
	wrapped := []byte("<p>FedACH</p>\n<p>FedACH began processing\n\t\tfor 12/03/2026 and is\n operating normally.<br>Next line.</p>")
	got = ParseMessageDetail(wrapped)
	want = "FedACH began processing for 12/03/2026 and is operating normally.\nNext line."
	if got != want {
		t.Errorf("ParseMessageDetail() =\n%q\nwant\n%q", got, want)
	}
}

func TestExtractText__LineBreak(t *testing.T) {
	// Single-line values, such as service names, get a space for <br>.
	doc, err := html.Parse(strings.NewReader("<table><tr><td>Fedwire<br/>Funds</td></tr></table>"))
	if err != nil {
		t.Fatal(err)
	}
	td := findElement(doc, "td")
	if got := extractText(td); got != "Fedwire Funds" {
		t.Errorf("extractText() = %q, want %q", got, "Fedwire Funds")
	}
}

func TestClient__Fetch(t *testing.T) {
	statusPage, err := os.ReadFile("testdata/service-status-2026-12-03.html")
	if err != nil {
		t.Fatal(err)
	}

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>another site</html>"))
	}))
	defer other.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/app/status/serviceStatus.do", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(statusPage)
	})
	mux.HandleFunc("/app/status/message.do", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("message " + r.URL.Query().Get("sId")))
	})
	mux.HandleFunc("/app/status/outage.do", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("outage " + r.URL.Query().Get("oId")))
	})
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/service-status/", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/broken", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	client := NewClient(WithBaseURL(server.URL))

	t.Run("status page", func(t *testing.T) {
		got, err := client.FetchStatusPage()
		if err != nil {
			t.Fatal(err)
		}
		if len(ParseStatusPage(got)) != 15 {
			t.Errorf("expected 15 services")
		}
	})

	t.Run("outage", func(t *testing.T) {
		if got, want := client.OutageURL("145787"), server.URL+"/app/status/outage.do?oId=145787"; got != want {
			t.Errorf("OutageURL() = %q, want %q", got, want)
		}
		got, err := client.FetchOutageDetail("145787")
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "outage 145787" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("message", func(t *testing.T) {
		got, err := client.FetchMessageDetail(server.URL + "/app/status/message.do?sId=4")
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "message 4" {
			t.Errorf("got %q", got)
		}
		if _, err := client.FetchMessageDetail(other.URL + "/app/status/message.do?sId=4"); err == nil {
			t.Error("expected an error for a URL on another host")
		}
	})

	t.Run("redirect to another host", func(t *testing.T) {
		_, err := client.get(server.URL + "/moved")
		if err == nil || !strings.Contains(err.Error(), "unexpected redirect") {
			t.Errorf("expected a redirect error, got %v", err)
		}
	})

	t.Run("non-2xx", func(t *testing.T) {
		_, err := client.get(server.URL + "/broken")
		if err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("expected a status error, got %v", err)
		}
		_, err = client.get(server.URL + "/missing")
		if err == nil || !strings.Contains(err.Error(), "404") {
			t.Errorf("expected a 404 error, got %v", err)
		}
	})
}

func TestResolveLink(t *testing.T) {
	tests := map[string]string{
		"/app/status/message.do?sId=4":       "https://app.frbservices.org/app/status/message.do?sId=4",
		"app/status/message.do?serviceId=1":  "https://app.frbservices.org/app/status/message.do?serviceId=1",
		"https://example.com/status":         "https://example.com/status",
		"":                                   "",
		"#":                                  "",
		"javascript:alert(1)":                "",
		"JavaScript:alert(1)":                "",
		"data:text/html;base64,PHNjcmlwdD4=": "",
		"vbscript:msgbox(1)":                 "",
	}
	for raw, want := range tests {
		if got := resolveLink(raw); got != want {
			t.Errorf("resolveLink(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestParseAlerts__Services(t *testing.T) {
	content, err := os.ReadFile("testdata/fedach-down.html")
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{
		"FedLine Advantage", "FedLine Command", "FedLine Direct", "FedLine Web", "FedMail",
		"Fedwire Funds", "FedNow", "Check 21",
	} {
		page := strings.ReplaceAll(string(content), "FedACH&reg;", name+"&reg;")
		page = strings.ReplaceAll(page, "FedACH", name)

		alerts := ParseAlerts([]byte(page))
		if len(alerts) != 1 || alerts[0].ServiceName != name || alerts[0].OutageID != "145787" {
			t.Errorf("%s: got alerts %+v", name, alerts)
		}
	}
}

func TestParseAlerts__FedACHAndFedLine(t *testing.T) {
	content, err := os.ReadFile("testdata/fedach-down.html")
	if err != nil {
		t.Fatal(err)
	}

	// An alert that names FedACH and FedLine products applies to each service.
	page := strings.Replace(string(content), "Affected Areas: </strong>", "Affected Areas: </strong>FedLine Advantage&reg;, FedLine Direct&reg;,", 1)
	if page == string(content) {
		t.Fatal("test page did not change")
	}

	alerts := ParseAlerts([]byte(page))
	got := make(map[string]string)
	for _, alert := range alerts {
		got[alert.ServiceName] = alert.OutageID
	}
	want := map[string]string{
		"FedACH":            "145787",
		"FedLine Advantage": "145787",
		"FedLine Direct":    "145787",
	}
	if len(alerts) != len(want) || !reflect.DeepEqual(got, want) {
		t.Errorf("got alerts %+v, want %v", alerts, want)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }

func TestWithHTTPClient(t *testing.T) {
	var gotURL string
	custom := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		gotURL = req.URL.String()
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("from custom client")),
			Request:    req,
		}, nil
	})}

	client := NewClient(WithBaseURL("http://status.test/"), WithHTTPClient(custom))
	got, err := client.FetchStatusPage()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "from custom client" {
		t.Errorf("got %q", got)
	}
	if want := "http://status.test/app/status/serviceStatus.do"; gotURL != want {
		t.Errorf("requested %q, want %q", gotURL, want)
	}

	if c := NewClient(WithHTTPClient(nil)); c.client.Timeout != defaultTimeout {
		t.Errorf("a nil client replaced the default, timeout = %v", c.client.Timeout)
	}
}

func TestClient__GetErrors(t *testing.T) {
	boom := errors.New("boom")

	t.Run("transport error", func(t *testing.T) {
		client := NewClient(WithBaseURL("http://status.test"), WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, boom }),
		}))
		if _, err := client.FetchStatusPage(); !errors.Is(err, boom) {
			t.Errorf("expected the transport error, got %v", err)
		}
	})

	t.Run("body read error", func(t *testing.T) {
		client := NewClient(WithBaseURL("http://status.test"), WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(failingBody{err: boom}), Request: req}, nil
			}),
		}))
		if _, err := client.FetchStatusPage(); !errors.Is(err, boom) {
			t.Errorf("expected the read error, got %v", err)
		}
	})

	t.Run("body size limit", func(t *testing.T) {
		var size int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("a"), size))
		}))
		defer server.Close()
		client := NewClient(WithBaseURL(server.URL))

		size = maxBodySize
		got, err := client.FetchStatusPage()
		if err != nil {
			t.Fatalf("a body of exactly %d bytes failed: %v", maxBodySize, err)
		}
		if len(got) != maxBodySize {
			t.Errorf("got %d bytes, want %d", len(got), maxBodySize)
		}

		size = maxBodySize + 1
		if _, err := client.FetchStatusPage(); err == nil || !strings.Contains(err.Error(), "larger than") {
			t.Errorf("expected a size error, got %v", err)
		}
	})
}
