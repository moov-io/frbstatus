package main

import (
	"errors"
	"strings"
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
