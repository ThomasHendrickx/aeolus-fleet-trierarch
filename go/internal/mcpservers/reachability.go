package mcpservers

import (
	"context"
	"errors"
	"net"
	"net/http"
	"syscall"
	"time"
)

// reachabilityTimeout bounds each probe, including DNS, connection and response headers.
const reachabilityTimeout = 2 * time.Second

// Checker checks the machine's route to MCP servers. The default client uses
// http.DefaultTransport, as the MCP reverse proxy does, and follows no redirects.
// Client may supply another transport for a machine boundary in tests.
type Checker struct {
	Client *http.Client
}

// Check returns the servers that answer HTTP, reasons for transport failures,
// and names whose GET requires authentication with no credential configured.
// Every invocation probes again, so recovery needs no configuration change.
func (c Checker) Check(ctx context.Context, list []Server) ([]Server, map[string]string, map[string]bool) {
	client := http.Client{}
	if c.Client != nil {
		client = *c.Client
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	reachable := []Server{}
	problems := map[string]string{}
	notSignedIn := map[string]bool{}
	for _, server := range list {
		status, reason := probe(ctx, &client, server.URL)
		if reason != "" {
			problems[server.Name] = reason
			continue
		}
		reachable = append(reachable, server)
		// The proxy adds configured credentials, so an anonymous refusal says nothing about them.
		if status == http.StatusUnauthorized && server.Credential == nil {
			notSignedIn[server.Name] = true
		}
	}
	return reachable, problems, notSignedIn
}

func probe(ctx context.Context, client *http.Client, url string) (int, string) {
	ctx, cancel := context.WithTimeout(ctx, reachabilityTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, "invalid server URL"
	}
	response, err := client.Do(request)
	if err == nil {
		response.Body.Close()
		return response.StatusCode, ""
	}
	// Report a cause, never the URL, headers or an error supplied by the server.
	var timeout net.Error
	var dns *net.DNSError
	switch {
	case errors.As(err, &timeout) && timeout.Timeout():
		return 0, "request timed out"
	case errors.As(err, &dns):
		return 0, "DNS lookup failed"
	case errors.Is(err, syscall.ECONNREFUSED):
		return 0, "connection refused"
	case errors.Is(err, context.Canceled):
		return 0, "request canceled"
	default:
		return 0, "HTTP request failed"
	}
}
