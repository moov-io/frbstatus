package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/moov-io/frbstatus/pkg/frbstatus"
)

func main() {
	unhealthyOnly := flag.Bool("unhealthy", false, "only report unhealthy services")
	format := flag.String("format", "table", "output format (table, json)")
	flag.Parse()

	client := frbstatus.NewClient()

	statusPage, err := client.FetchStatusPage()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error fetching status page: %v\n", err)
		os.Exit(1)
	}

	services := frbstatus.ParseStatusPage(statusPage)
	if len(services) == 0 {
		fmt.Fprintf(os.Stderr, "Error parsing status page: %v\n", frbstatus.ErrNoServices)
		fmt.Fprintf(os.Stderr, "The page layout probably changed. Open %s to see the status.\n", frbstatus.PublicStatusURL)
		os.Exit(1)
	}
	alerts := frbstatus.ParseAlerts(statusPage)

	var outputServices []frbstatus.Service
	for _, svc := range services {
		if *unhealthyOnly && !frbstatus.IsUnhealthy(svc.Status) {
			continue
		}
		outputServices = append(outputServices, svc)
	}

	switch *format {
	case "json":
		outputJSON(outputServices)
	default:
		outputTable(outputServices, *unhealthyOnly)
	}

	if webhookURL := os.Getenv("SLACK_WEBHOOK_URL"); webhookURL != "" {
		alertMap := make(map[string]frbstatus.Alert)
		for _, alert := range alerts {
			alertMap[alert.ServiceName] = alert
		}
		for i := range services {
			if frbstatus.IsUnhealthy(services[i].Status) {
				if alert, ok := alertMap[services[i].Name]; ok && alert.OutageID != "" {
					services[i].OutletURL = client.OutageURL(alert.OutageID)
				}
				sendToSlack(client, webhookURL, services[i])
			}
		}
	}
}

func outputTable(services []frbstatus.Service, unhealthyOnly bool) {
	fmt.Printf("\nFRB Service Status\n")
	fmt.Printf("==================\n\n")

	fmt.Printf("%-30s %s\n", "SERVICE", "STATUS")
	fmt.Printf("%-30s %s\n", strings.Repeat("-", 30), strings.Repeat("-", 20))

	for _, svc := range services {
		status := svc.Status
		if frbstatus.IsUnhealthy(svc.Status) {
			status = fmt.Sprintf("⚠️  %s", svc.Status)
			if svc.OutletURL != "" {
				status += fmt.Sprintf(" - %s", svc.OutletURL)
			}
		}
		fmt.Printf("%-30s %s\n", svc.Name, status)
	}
}

func outputJSON(services []frbstatus.Service) {
	data, _ := json.MarshalIndent(services, "", "  ")
	fmt.Println(string(data))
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

func sendToSlack(client *frbstatus.StatusClient, webhookURL string, svc frbstatus.Service) {
	message := buildSlackMessage(client, svc)

	webhook := map[string]interface{}{
		"text": message,
	}

	data, _ := json.Marshal(webhook)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, "POST", webhookURL, strings.NewReader(string(data)))
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error sending to Slack: %v\n", err)
		return
	}
	defer resp.Body.Close()
}
