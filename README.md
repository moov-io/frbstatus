[![Moov Banner Logo](https://user-images.githubusercontent.com/20115216/104214617-885b3c80-53ec-11eb-8ce0-9fc745fb5bfc.png)](https://github.com/moov-io)

[![GoDoc](https://godoc.org/github.com/moov-io/frbstatus?status.svg)](https://godoc.org/github.com/moov-io/frbstatus)
[![Build Status](https://github.com/moov-io/frbstatus/workflows/Go/badge.svg)](https://github.com/moov-io/frbstatus/actions)
[![Repo Size](https://img.shields.io/github/languages/code-size/moov-io/frbstatus?label=project%20size)](https://github.com/moov-io/frbstatus)
[![MIT License](https://img.shields.io/badge/license-MIT-blue.svg)](https://raw.githubusercontent.com/moov-io/frbstatus/master/LICENSE)
[![Slack Channel](https://img.shields.io/badge/slack-join-e01563)](https://slack.moov.io/)
[![GitHub Stars](https://img.shields.io/github/stars/moov-io/frbstatus)](https://github.com/moov-io/frbstatus)
[![Ask DeepWiki](https://deepwiki.com/badge.svg)](https://deepwiki.com/moov-io/frbstatus)

# FRB Status CLI

A CLI tool to monitor the status of [Federal Reserve services](https://www.frbservices.org/service-status/) and be alerted to issues via Slack.

## Installation

### Download a release

Download the archive for your system from the [releases page](https://github.com/moov-io/frbstatus/releases). Check it against the checksums file in the release. Then unpack it and run `frbstatus`:

```bash
tar -xzf frbstatus_<version>_linux_amd64.tar.gz
./frbstatus -version
```

### Build with Go

This needs Go 1.26 or newer.

```bash
go install github.com/moov-io/frbstatus@latest
```

`go install` puts the `frbstatus` binary in `$(go env GOBIN)` when that is set, and in `$(go env GOPATH)/bin` otherwise. Add that directory to your `PATH`:

```bash
export PATH="$PATH:$(d=$(go env GOBIN); echo "${d:-$(go env GOPATH)/bin}")"
```

## Usage

```bash
frbstatus                  # Show all services in table format
frbstatus -unhealthy       # Only show unhealthy services
frbstatus -format json     # Output in JSON format
frbstatus -exit-code       # Exit with code 3 if a service is unhealthy
frbstatus -version         # Show the version
```

The status page at https://www.frbservices.org/service-status/ shows the status
inside an iframe. This tool reads the page in that iframe,
https://app.frbservices.org/app/status/serviceStatus.do, and the message pages
it links to. The Federal Reserve does not publish a JSON or RSS feed of the status.

If the page has no services, or the request fails, the tool prints an error to
stderr and exits with code 1. An empty result is never a healthy result.

Example CLI Usage (real output from 2026-12-03):

```
$ frbstatus
```
```
FRB Service Status
==================

SERVICE                        STATUS
------------------------------ --------------------
Account Services               Normal Operations
Central Bank                   Normal Operations
Check 21                       Normal Operations
Check Adjustments              Normal Operations
FedACH                         Normal Operations
FedCash                        Normal Operations
FedNow                         Normal Operations
Fedwire Funds                  Normal Operations
Fedwire Securities             Normal Operations
National Settlement            Normal Operations
FedLine Advantage              Normal Operations
FedLine Command                Normal Operations
FedLine Direct                 Normal Operations
FedLine Web                    Normal Operations
FedMail                        Normal Operations
```

## Slack Alerts

Set the Slack webhook URL to receive alerts for unhealthy services:

```bash
SLACK_WEBHOOK_URL="https://hooks.slack.com/services/..." \
  frbstatus
```

When a Slack webhook URL is set, the tool will:
- Find unhealthy services (Service Issue or Service Disruption)
- Fetch the details of the issue. This is the outage page when the page has an alert for the service. Otherwise it is the message page of the service.
- Send a message to Slack with the service name, the update times from the outage page (or the time and text from the message page when there is no alert), and a link

The tool sends an alert for every unhealthy service on every run. It does this with or without the `-unhealthy` flag. The `-unhealthy` flag changes only what the tool prints. The tool keeps no state, so a long issue sends the same alert on each run. Run the tool at an interval that you accept for repeat alerts. A check every 30 minutes is a good start.

If Slack returns a status other than 2xx, or the request fails, the tool prints the error to stderr and exits with code 1. The error does not include the webhook URL.

## Run on a schedule

The tool runs once and exits. Use a scheduler to run it at an interval.

### cron

```cron
*/30 * * * * set -a; . /etc/frbstatus.env; set +a; /usr/local/bin/frbstatus -unhealthy -exit-code >/dev/null
```

Load `SLACK_WEBHOOK_URL` from `/etc/frbstatus.env`. The file should be readable only by the user that runs the job.

cron sends the output of a failed run to the user by email. The tool writes errors to stderr, so you see them when the page cannot be read.

### systemd timer

`/etc/systemd/system/frbstatus.service`:

```ini
[Unit]
Description=Check the Federal Reserve service status

[Service]
Type=oneshot
EnvironmentFile=/etc/frbstatus.env
ExecStart=/usr/local/bin/frbstatus -unhealthy
```

`/etc/frbstatus.env`:

```
SLACK_WEBHOOK_URL=https://hooks.slack.com/services/...
```

`/etc/systemd/system/frbstatus.timer`:

```ini
[Unit]
Description=Check the Federal Reserve service status every 30 minutes

[Timer]
OnCalendar=*:0/30
Persistent=true

[Install]
WantedBy=timers.target
```

Enable it with `systemctl enable --now frbstatus.timer`. A failed run shows in `systemctl status frbstatus.service` and in `journalctl -u frbstatus.service`.

### Kubernetes CronJob

This project does not publish a container image. Build an image from the Dockerfile in this repository. The Dockerfile builds a static binary. The build sets `CGO_ENABLED=0`. Push the image to your registry:

```bash
docker build -t YOUR_REGISTRY/frbstatus:VERSION .
docker push YOUR_REGISTRY/frbstatus:VERSION
```

Create a Secret for the Slack webhook URL:

```bash
kubectl create secret generic frbstatus --from-literal=slack-webhook-url='https://hooks.slack.com/services/...'
```

Apply this CronJob. Set `image` to the image that you built and pushed.

```yaml
apiVersion: batch/v1
kind: CronJob
metadata:
  name: frbstatus
spec:
  schedule: "*/30 * * * *"
  concurrencyPolicy: Forbid
  jobTemplate:
    spec:
      backoffLimit: 0
      template:
        spec:
          restartPolicy: Never
          containers:
            - name: frbstatus
              # Build and push your image from the Dockerfile in this repository:
              #   docker build -t YOUR_REGISTRY/frbstatus:VERSION .
              #   docker push YOUR_REGISTRY/frbstatus:VERSION
              image: YOUR_REGISTRY/frbstatus:VERSION
              args: ["-unhealthy"]
              env:
                - name: SLACK_WEBHOOK_URL
                  valueFrom:
                    secretKeyRef:
                      name: frbstatus
                      key: slack-webhook-url
```

### GitHub Actions

This repository runs [notify.yml](.github/workflows/notify.yml) every 30 minutes.

To use this workflow:

1. Fork this repository and enable GitHub Actions in the fork. Or, copy `.github/workflows/notify.yml` into your repository. The workflow runs `go run .`, which needs the source code of this project. In a copy, change `go run .` to `go run github.com/moov-io/frbstatus@VERSION`.
2. In your repository, go to **Settings > Secrets and variables > Actions**. Add a repository secret named `SLACK_WEBHOOK_URL` with your Slack webhook URL.

If the secret is empty, the workflow prints a warning and sends no alerts. A failed run means the status page could not be read or Slack rejected a message.

## Flags

| Flag             | Description                                                      |
|------------------|------------------------------------------------------------------|
| `-format string` | Output format: `table` or `json` (default: `table`). Any other value exits with code 2. |
| `-unhealthy`     | Only print unhealthy services                                    |
| `-exit-code`     | Exit with code 3 when a service is unhealthy                     |
| `-version`       | Print the version and exit                                       |

## Exit codes

| Code | Meaning                                                                                   |
|------|-------------------------------------------------------------------------------------------|
| 0    | The status was read. With `-exit-code`, no service is unhealthy.                          |
| 1    | An error. The status page could not be fetched, it has no services, or Slack rejected a message. |
| 2    | A flag is not valid.                                                                      |
| 3    | A service is unhealthy. The tool uses this code only with `-exit-code`.                   |

Without `-exit-code`, unhealthy services do not change the exit code. A Slack error (code 1) has priority over code 3.

## JSON output

`-format json` prints an array of services. The array is `[]` when no service matches, for example with `-unhealthy` and no unhealthy service.

```json
[
  {
    "Name": "FedACH",
    "Status": "Normal Operations",
    "DetailURL": "https://app.frbservices.org/app/status/message.do?sId=4",
    "OutletURL": "https://app.frbservices.org/app/status/message.do?sId=4"
  }
]
```

- `Name` and `Status` are the text from the status page. The CLI prints the status text with no change.
- The parser reads the `alt` text of the status icon. The live page uses these values: `Normal Operations`, `Service Issue/Industry Alert`, and `Service Disruption`. Older pages and the test files also use `Service Issue`. In the table, an unhealthy service also gets a warning symbol and a link.
- `DetailURL` is the message page of the service. It is `https://www.frbservices.org/service-status/` when the service has no message page.
- `OutletURL` is the outage page when the status page has an alert for the service. Otherwise it is the same as `DetailURL`.

## Library

The `pkg/frbstatus` package has the client and the parser. See the [package documentation](https://pkg.go.dev/github.com/moov-io/frbstatus/pkg/frbstatus).

## License

[MIT](LICENSE)
