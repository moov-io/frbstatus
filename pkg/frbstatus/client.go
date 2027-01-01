package frbstatus

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/net/html"
)

const (
	// DefaultBaseURL is the host that serves the Federal Reserve service status
	// application. The public page https://www.frbservices.org/service-status/
	// only embeds this application in an iframe, so the data is read from here.
	DefaultBaseURL = "https://app.frbservices.org"

	// PublicStatusURL is the page people open in a browser.
	PublicStatusURL = "https://www.frbservices.org/service-status/"

	statusPath = "/app/status/serviceStatus.do"

	defaultTimeout = 30 * time.Second
	maxBodySize    = 16 << 20
)

// ErrNoServices is returned by callers when a status page has no service rows.
// An empty list means the page layout changed. It does not mean all is well.
var ErrNoServices = errors.New("frbstatus: no services found on the status page")

// Service is one row of the status table.
//
// DetailURL is the page with the latest message for the service. It is the
// public status page when the service has no message page. ParseStatusPage
// sets OutletURL to DetailURL. The CLI sets OutletURL to the outage page
// when an alert names the service.
type Service struct {
	Name      string
	Status    string
	DetailURL string
	OutletURL string
}

// StatusClient reads the Federal Reserve service status pages.
type StatusClient struct {
	client  *http.Client
	baseURL string
}

// Option changes how a StatusClient is built.
type Option func(*StatusClient)

// WithBaseURL sets the host the client reads from. It is mostly used in tests.
func WithBaseURL(baseURL string) Option {
	return func(c *StatusClient) {
		c.baseURL = strings.TrimRight(baseURL, "/")
	}
}

// WithHTTPClient sets the HTTP client used for requests.
func WithHTTPClient(client *http.Client) Option {
	return func(c *StatusClient) {
		if client != nil {
			c.client = client
		}
	}
}

// NewClient returns a StatusClient that reads from DefaultBaseURL with a 30
// second timeout. Use the options to change this.
func NewClient(opts ...Option) *StatusClient {
	jar, _ := cookiejar.New(nil)
	c := &StatusClient{
		client: &http.Client{
			Jar:     jar,
			Timeout: defaultTimeout,
		},
		baseURL: DefaultBaseURL,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// FetchStatusPage returns the HTML of the service status page.
// It returns an error for a non-2xx response and for a redirect to another host.
func (c *StatusClient) FetchStatusPage() ([]byte, error) {
	return c.get(c.baseURL + statusPath)
}

// FetchOutageDetail returns the HTML of the outage page for an outage ID.
func (c *StatusClient) FetchOutageDetail(outageID string) ([]byte, error) {
	return c.get(c.OutageURL(outageID))
}

// FetchMessageDetail returns the HTML of a service message page. The URL
// must be on the same host as the client, such as a Service.DetailURL.
func (c *StatusClient) FetchMessageDetail(messageURL string) ([]byte, error) {
	if !c.sameHost(messageURL) {
		return nil, fmt.Errorf("refusing to fetch %q: not on %s", messageURL, c.baseURL)
	}
	return c.get(messageURL)
}

// OutageURL returns the full URL of the outage page for an outage ID.
func (c *StatusClient) OutageURL(outageID string) string {
	return fmt.Sprintf("%s/app/status/outage.do?oId=%s", c.baseURL, url.QueryEscape(outageID))
}

func (c *StatusClient) sameHost(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	base, err := url.Parse(c.baseURL)
	if err != nil {
		return false
	}
	return u.Host == base.Host
}

func (c *StatusClient) get(target string) ([]byte, error) {
	resp, err := c.client.Get(target)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.Request != nil && resp.Request.URL != nil && !c.sameHost(resp.Request.URL.String()) {
		return nil, fmt.Errorf("unexpected redirect: %s went to %s", target, resp.Request.URL)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("unexpected response from %s: %s", target, resp.Status)
	}

	return readBody(resp.Body)
}

func readBody(body io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxBodySize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBodySize {
		return nil, fmt.Errorf("response is larger than %d bytes", maxBodySize)
	}
	return data, nil
}

// ParseStatusPage returns the services in the tables of a status page. It
// returns no services when the page has no service table.
func ParseStatusPage(htmlContent []byte) []Service {
	doc, _ := html.Parse(strings.NewReader(string(htmlContent)))

	var services []Service

	var inServiceTable bool

	var f func(*html.Node)
	f = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "table" {
			inServiceTable = isServiceTable(n)
		}

		if inServiceTable && n.Type == html.ElementNode && n.Data == "tr" {
			svc := parseServiceTr(n)
			if svc.Name != "" && svc.Status != "" {
				services = append(services, svc)
			}
		}

		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}

	f(doc)

	return services
}

func isServiceTable(table *html.Node) bool {
	for c := table.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "thead" {
			for th := c.FirstChild; th != nil; th = th.NextSibling {
				if th.Type == html.ElementNode && th.Data == "tr" {
					for cell := th.FirstChild; cell != nil; cell = cell.NextSibling {
						if cell.Type == html.ElementNode && cell.Data == "th" {
							text := extractText(cell)
							if strings.Contains(text, "Services") || strings.Contains(text, "Status") {
								return true
							}
						}
					}
				}
			}
		}
	}
	return false
}

func parseServiceTr(trNode *html.Node) Service {
	service := Service{}

	tds := 0
	for c := trNode.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || c.Data != "td" {
			continue
		}
		tds++
		if tds == 1 {
			service.Name = extractText(c)
		}
		if tds >= 2 && service.Status == "" {
			if img := findElement(c, "img"); img != nil {
				service.Status = attrValue(img, "alt")
			}
		}
		// The link to the service message is in the name cell on the current
		// page. Older pages had it in the status cell.
		if service.DetailURL == "" {
			if a := findElement(c, "a"); a != nil {
				service.DetailURL = linkFromAnchor(a)
			}
		}
	}

	if service.DetailURL == "" {
		service.DetailURL = PublicStatusURL
	}
	service.OutletURL = service.DetailURL

	return service
}

func findElement(n *html.Node, tag string) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == tag {
			return c
		}
		if found := findElement(c, tag); found != nil {
			return found
		}
	}
	return nil
}

func attrValue(n *html.Node, key string) string {
	for _, attr := range n.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

var quotedValue = regexp.MustCompile(`['"]([^'"]+)['"]`)

// linkFromAnchor returns the full URL an anchor opens. It reads the onclick
// handler first (location.href or window.open) and then href.
func linkFromAnchor(a *html.Node) string {
	if onclick := attrValue(a, "onclick"); strings.Contains(onclick, "location.href=") || strings.Contains(onclick, "window.open(") {
		if m := quotedValue.FindStringSubmatch(onclick); m != nil {
			if link := resolveLink(m[1]); link != "" {
				return link
			}
		}
	}
	return resolveLink(attrValue(a, "href"))
}

// resolveLink returns the full URL for a link on the status page. It returns
// "" for an empty link, a fragment link, and any link that is not http or https.
func resolveLink(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "#") {
		return ""
	}
	base, _ := url.Parse(DefaultBaseURL + "/")
	ref, err := base.Parse(raw)
	if err != nil || (ref.Scheme != "http" && ref.Scheme != "https") {
		return ""
	}
	return ref.String()
}

// ParseMessageDetail returns the update time and the text from a service
// message page (message.do). Each item is on its own line.
func ParseMessageDetail(htmlContent []byte) string {
	doc, _ := html.Parse(strings.NewReader(string(htmlContent)))

	var lines []string
	first := true

	var f func(*html.Node)
	f = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "p" {
			// The first paragraph has the service name and status icon.
			if first {
				first = false
				return
			}
			text := extractTextLines(n)
			// Keep "Last Updated: ..." on one line. Preserve <br> line breaks
			// in the rest of the message so phrases do not run together.
			if after, ok := strings.CutPrefix(strings.Join(strings.Fields(text), " "), "Last Updated:"); ok {
				text = "Last Updated: " + strings.TrimSpace(after)
			} else {
				text = collapseSpaceKeepNewlines(text)
			}
			if text != "" {
				lines = append(lines, text)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}

	f(doc)

	return strings.Join(lines, "\n")
}

// ParseOutageDetail returns the update times and text of an outage page. Each
// item is on its own line.
func ParseOutageDetail(htmlContent []byte) string {
	doc, _ := html.Parse(strings.NewReader(string(htmlContent)))

	var details []string

	var f func(*html.Node)
	f = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "td" {
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				if child.Type == html.ElementNode && child.Data == "strong" {
					timestamp := extractText(child)
					if timestamp != "" {
						details = append(details, timestamp)
					}
				} else if len(details) > 0 && child.Type == html.TextNode {
					text := strings.TrimSpace(child.Data)
					if text != "" {
						details = append(details, text)
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}

	f(doc)

	return strings.Join(details, "\n")
}

// extractText returns the text in n on one line. <br> tags become spaces, so
// that words on each side of a break do not run together.
func extractText(n *html.Node) string {
	return walkText(n, " ", false)
}

// extractTextLines returns the text in n. <br> tags become newlines. Other
// whitespace in the HTML source, including newlines, becomes spaces.
func extractTextLines(n *html.Node) string {
	return walkText(n, "\n", true)
}

func walkText(n *html.Node, br string, normalizeSpace bool) string {
	var buf strings.Builder
	var f func(*html.Node)
	f = func(n *html.Node) {
		if n.Type == html.TextNode {
			if normalizeSpace {
				buf.WriteString(strings.Map(func(r rune) rune {
					if unicode.IsSpace(r) {
						return ' '
					}
					return r
				}, n.Data))
			} else {
				buf.WriteString(n.Data)
			}
		}
		if n.Type == html.ElementNode && n.Data == "br" {
			buf.WriteString(br)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}
	f(n)
	return strings.TrimSpace(buf.String())
}

// collapseSpaceKeepNewlines joins whitespace on each line and keeps the
// newlines that extractTextLines made from <br> tags.
func collapseSpaceKeepNewlines(s string) string {
	parts := strings.Split(s, "\n")
	for i, part := range parts {
		parts[i] = strings.Join(strings.Fields(part), " ")
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// IsUnhealthy reports if a status is a service issue or a service disruption.
// The status icon text can be "Service Issue" or "Service Issue/Industry Alert".
func IsUnhealthy(status string) bool {
	return strings.HasPrefix(status, "Service Issue") || strings.HasPrefix(status, "Service Disruption")
}

// ExtractOutageID returns the oId value of an outage URL, or "" if it has none.
func ExtractOutageID(url string) string {
	parts := strings.Split(url, "oId=")
	if len(parts) == 2 {
		return parts[1]
	}
	return ""
}

// ParseAlerts returns the alerts in the Alert section of a status page. Each
// alert has the name of a service and the ID of its outage page.
func ParseAlerts(htmlContent []byte) []Alert {
	doc, _ := html.Parse(strings.NewReader(string(htmlContent)))

	var alerts []Alert

	var f func(*html.Node)
	f = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "h2" {
			if strings.Contains(extractText(n), "Alert") {
				names, outageID := parseAlertSection(n)
				if outageID != "" {
					// An alert can name more than one service. Add the alert
					// for each service, so that each one gets the outage link.
					for _, name := range names {
						alerts = append(alerts, Alert{ServiceName: name, OutageID: outageID})
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}

	f(doc)

	return alerts
}

func parseAlertSection(h2 *html.Node) (names []string, outageID string) {
	for c := h2.NextSibling; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "h2" {
			break
		}
		if c.Type == html.ElementNode && c.Data == "p" {
			names = extractServicesFromAlert(c)
			for link := c.FirstChild; link != nil; link = link.NextSibling {
				if link.Type == html.ElementNode && link.Data == "a" {
					for _, attr := range link.Attr {
						if attr.Key == "onclick" {
							if id := extractOutageIDFromOnClick(attr.Val); id != "" {
								outageID = id
							}
						}
					}
				}
			}
		}
	}

	return names, outageID
}

// alertServices are the service names that an alert can name, as they appear
// in the status table. No name contains another name.
var alertServices = []string{
	"FedLine Advantage",
	"FedLine Command",
	"FedLine Direct",
	"FedLine Web",
	"FedMail",
	"FedACH",
	"Fedwire Funds",
	"Fedwire Securities",
	"FedNow",
	"FedCash",
	"Account Services",
	"Check 21",
	"Check Adjustments",
	"Central Bank",
	"National Settlement",
}

// serviceMarks removes the trademark signs that follow product names.
var serviceMarks = strings.NewReplacer("®", "", "™", "", "\u00a0", " ")

// extractServicesFromAlert returns each service name that the alert names.
func extractServicesFromAlert(p *html.Node) []string {
	text := strings.Join(strings.Fields(serviceMarks.Replace(extractText(p))), " ")
	var names []string
	for _, name := range alertServices {
		if strings.Contains(text, name) {
			names = append(names, name)
		}
	}
	return names
}

func extractOutageIDFromOnClick(onclick string) string {
	parts := strings.Split(onclick, "oId=")
	if len(parts) == 2 {
		id := strings.Split(parts[1], "'")[0]
		return id
	}
	return ""
}

// Alert is an alert from a status page.
type Alert struct {
	ServiceName string
	OutageID    string
}
