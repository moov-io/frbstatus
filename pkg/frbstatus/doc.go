// Package frbstatus reads the Federal Reserve Financial Services status page.
//
// The page at https://www.frbservices.org/service-status/ shows the status in
// an iframe. The StatusClient reads the page in that iframe, which is
// https://app.frbservices.org/app/status/serviceStatus.do. The Federal Reserve
// has no JSON or RSS feed for the status.
//
// Use FetchStatusPage to get the page, ParseStatusPage to read the services
// and IsUnhealthy to check a status:
//
//	client := frbstatus.NewClient()
//	page, err := client.FetchStatusPage()
//	if err != nil {
//		return err
//	}
//	services := frbstatus.ParseStatusPage(page)
//	if len(services) == 0 {
//		return frbstatus.ErrNoServices // the page layout changed
//	}
//	for _, svc := range services {
//		if frbstatus.IsUnhealthy(svc.Status) {
//			fmt.Printf("%s: %s\n", svc.Name, svc.Status)
//		}
//	}
//
// A page with no services is a failure. It does not mean that all is well.
package frbstatus
