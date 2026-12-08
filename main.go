package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/moov-io/frbstatus/pkg/frbstatus"
)

// Exit codes. Errors are 1, bad flags are 2, and unhealthy services are 3
// when the -exit-code flag is set.
const (
	exitOK        = 0
	exitError     = 1
	exitUsage     = 2
	exitUnhealthy = 3
)

// These values are set at build time by goreleaser (-X main.version=...).
var (
	version = "dev"
	commit  = ""
	date    = ""
)

func versionString() string {
	v := version
	if v == "dev" {
		// A binary from "go install module@version" has the version in the build info.
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
			v = info.Main.Version
		}
	}
	out := "frbstatus " + v
	if commit != "" {
		out += " (commit " + commit
		if date != "" {
			out += ", built " + date
		}
		out += ")"
	}
	return out
}

func main() {
	// A closed stdout pipe (frbstatus -format json | head -n 0) would kill
	// the process with SIGPIPE before Slack alerts are sent. Ignore SIGPIPE
	// so the write returns EPIPE instead.
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv, frbstatus.NewClient(), http.DefaultClient))
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string, client *frbstatus.StatusClient, httpClient *http.Client) int {
	fs := flag.NewFlagSet("frbstatus", flag.ContinueOnError)
	fs.SetOutput(stderr)
	unhealthyOnly := fs.Bool("unhealthy", false, "only print unhealthy services")
	format := fs.String("format", "table", "output format (table, json)")
	exitCode := fs.Bool("exit-code", false, fmt.Sprintf("exit with code %d when a service is unhealthy", exitUnhealthy))
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	if *showVersion {
		if _, err := fmt.Fprintln(stdout, versionString()); err != nil {
			fmt.Fprintf(stderr, "Error writing version: %v\n", err)
			return exitError
		}
		return exitOK
	}

	switch *format {
	case "table", "json":
	default:
		fmt.Fprintf(stderr, "Error: unknown format %q, use table or json\n", *format)
		return exitUsage
	}

	statusPage, err := client.FetchStatusPage()
	if err != nil {
		fmt.Fprintf(stderr, "Error fetching status page: %v\n", err)
		return exitError
	}

	services := frbstatus.ParseStatusPage(statusPage)
	if len(services) == 0 {
		fmt.Fprintf(stderr, "Error parsing status page: %v\n", frbstatus.ErrNoServices)
		fmt.Fprintf(stderr, "The page layout probably changed. Open %s to see the status.\n", frbstatus.PublicStatusURL)
		return exitError
	}
	alerts := frbstatus.ParseAlerts(statusPage)
	alertMap := make(map[string]frbstatus.Alert)
	for _, alert := range alerts {
		alertMap[alert.ServiceName] = alert
	}
	for i := range services {
		if frbstatus.IsUnhealthy(services[i].Status) {
			if alert, ok := alertMap[services[i].Name]; ok && alert.OutageID != "" {
				services[i].OutletURL = client.OutageURL(alert.OutageID)
			}
		}
	}

	outputServices := make([]frbstatus.Service, 0, len(services))
	unhealthy := 0
	for _, svc := range services {
		if frbstatus.IsUnhealthy(svc.Status) {
			unhealthy++
		} else if *unhealthyOnly {
			continue
		}
		outputServices = append(outputServices, svc)
	}

	code := exitOK

	// A failed write does not stop the Slack alerts below.
	switch *format {
	case "json":
		if err := outputJSON(stdout, outputServices); err != nil {
			fmt.Fprintf(stderr, "Error writing JSON: %v\n", err)
			code = exitError
		}
	default:
		if err := outputTable(stdout, outputServices); err != nil {
			fmt.Fprintf(stderr, "Error writing table: %v\n", err)
			code = exitError
		}
	}

	// Slack alerts are sent for every unhealthy service on every run. The
	// -unhealthy flag only changes what is printed.
	if webhookURL := getenv("SLACK_WEBHOOK_URL"); webhookURL != "" {
		for i := range services {
			if frbstatus.IsUnhealthy(services[i].Status) {
				message := buildSlackMessage(client, services[i])
				if err := sendToSlack(httpClient, webhookURL, message); err != nil {
					fmt.Fprintf(stderr, "Error sending %s alert to Slack: %v\n", services[i].Name, err)
					code = exitError
				}
			}
		}
	}

	if code == exitOK && *exitCode && unhealthy > 0 {
		code = exitUnhealthy
	}
	return code
}

// outputTable writes the services as a table. It returns the first write error.
func outputTable(out io.Writer, services []frbstatus.Service) error {
	w := bufio.NewWriter(out)
	fmt.Fprintf(w, "\nFRB Service Status\n")
	fmt.Fprintf(w, "==================\n\n")

	fmt.Fprintf(w, "%-30s %s\n", "SERVICE", "STATUS")
	fmt.Fprintf(w, "%-30s %s\n", strings.Repeat("-", 30), strings.Repeat("-", 20))

	for _, svc := range services {
		status := svc.Status
		if frbstatus.IsUnhealthy(svc.Status) {
			status = fmt.Sprintf("⚠️  %s", svc.Status)
			if svc.OutletURL != "" {
				status += fmt.Sprintf(" - %s", svc.OutletURL)
			}
		}
		fmt.Fprintf(w, "%-30s %s\n", svc.Name, status)
	}
	return w.Flush()
}

// outputJSON writes the services as a JSON array. The array is [] when empty.
// The keys are the Go field names: Name, Status, DetailURL and OutletURL.
func outputJSON(w io.Writer, services []frbstatus.Service) error {
	if services == nil {
		services = []frbstatus.Service{}
	}
	data, err := json.MarshalIndent(services, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}

// detailFetcher gets the pages that have the details of an issue.
type detailFetcher interface {
	FetchOutageDetail(outageID string) ([]byte, error)
	FetchMessageDetail(messageURL string) ([]byte, error)
}

// slackEscape escapes the characters that Slack reads as markup.
var slackEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

const maxDetailLength = 1000

// buildSlackMessage makes the Slack text for one unhealthy service. If the
// details cannot be fetched, the message is still made with the service name
// and a link, so an alert is never lost.
func buildSlackMessage(fetcher detailFetcher, svc frbstatus.Service) string {
	message := fmt.Sprintf(
		"*⚠️ FRB Service Issue: %s*",
		slackEscape.Replace(svc.Name),
	)

	link := svc.DetailURL

	switch {
	case strings.Contains(svc.OutletURL, "outage.do"):
		link = svc.OutletURL

		outageDetail, err := fetcher.FetchOutageDetail(frbstatus.ExtractOutageID(svc.OutletURL))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error fetching outage detail: %v\n", err)
			break
		}

		lines := strings.Split(frbstatus.ParseOutageDetail(outageDetail), "\n")
		for i, line := range lines {
			if i >= 5 {
				break
			}
			if strings.Contains(line, "Eastern Time") {
				message += fmt.Sprintf("\n\n%s", slackEscape.Replace(line))
			}
		}

	case strings.Contains(svc.DetailURL, "message.do"):
		messageDetail, err := fetcher.FetchMessageDetail(svc.DetailURL)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error fetching message detail: %v\n", err)
			break
		}

		if details := frbstatus.ParseMessageDetail(messageDetail); details != "" {
			if runes := []rune(details); len(runes) > maxDetailLength {
				details = string(runes[:maxDetailLength]) + "..."
			}
			message += fmt.Sprintf("\n\n%s", slackEscape.Replace(details))
		}
	}

	return message + fmt.Sprintf("\n\n<%s|View Details>", link)
}

// sendToSlack posts a message to a Slack webhook. It returns an error for a
// transport error and for a non-2xx response. A short response body is in the
// error. The webhook URL and its path are replaced with "[redacted]".
func sendToSlack(httpClient *http.Client, webhookURL string, message string) error {
	data, err := json.Marshal(map[string]string{"text": message})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, strings.NewReader(string(data)))
	if err != nil {
		return errors.New("invalid SLACK_WEBHOOK_URL")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		// The error can have a redirect Location with the webhook path.
		return errors.New(redactWebhook(webhookURL, err.Error()))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		// Do not use resp.Status. Its reason phrase comes from the server and
		// can have the webhook path.
		status := strings.TrimSpace(fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode)))
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxSlackErrorBody+1))
		if err != nil || len(body) > maxSlackErrorBody {
			// A cut body can have part of the webhook path that redactWebhook
			// does not find, so do not show it.
			return fmt.Errorf("slack returned %s (the response body cannot be shown)", status)
		}
		return fmt.Errorf("slack returned %s: %s", status, redactWebhook(webhookURL, strings.TrimSpace(string(body))))
	}
	return nil
}

// maxSlackErrorBody is the largest Slack error body that is put in an error.
const maxSlackErrorBody = 1024

// redactWebhook replaces the webhook URL and its path so a Slack error body
// cannot leak the secret.
func redactWebhook(webhookURL, text string) string {
	text = strings.ReplaceAll(text, webhookURL, "[redacted]")
	if u, err := url.Parse(webhookURL); err == nil && u.Path != "" && u.Path != "/" {
		text = strings.ReplaceAll(text, u.Path, "[redacted]")
	}
	return text
}
