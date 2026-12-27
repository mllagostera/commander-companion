package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/getsentry/sentry-go"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/recover"

	"github.com/usuario/commander-companion-backend/internal/common"
	"github.com/usuario/commander-companion-backend/internal/config"
)

var errDatabaseDown = errors.New("database down")

// newSentryTestApp mounts the Sentry middlewares as main does, with the
// production options and a transport that keeps the events in memory.
func newSentryTestApp(t *testing.T) (*fiber.App, *sentry.MockTransport) {
	t.Helper()

	transport := &sentry.MockTransport{}
	opts := sentryOptions(&config.Config{SentryDSN: "https://key@sentry.invalid/1", SentryTracesSampleRate: 1})
	opts.Transport = transport
	previous := sentry.CurrentHub().Client()
	if err := sentry.Init(opts); err != nil {
		t.Fatalf("sentry.Init: %v", err)
	}
	t.Cleanup(func() { sentry.CurrentHub().BindClient(previous) })

	app := fiber.New(fiber.Config{ErrorHandler: common.ErrorHandler})
	app.Use(recover.New())
	useSentry(app)
	app.Post("/ok", func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusCreated) })
	app.Post("/direct", func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusTeapot) })
	app.Post("/domain", func(*fiber.Ctx) error { return common.ErrUnauthorized })
	app.Post("/unexpected", func(*fiber.Ctx) error { return errDatabaseDown })
	app.Post("/panic", func(*fiber.Ctx) error { panic("boom") })
	return app, transport
}

// sendToSentryTestApp sends req and returns the response status.
func sendToSentryTestApp(t *testing.T, app *fiber.App, req *http.Request) int {
	t.Helper()

	res, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

// tracedStatuses returns the status code of each transaction in events, and how
// many of the events are errors.
func tracedStatuses(events []*sentry.Event) (statuses []any, captured int) {
	for _, event := range events {
		if event.Type != "transaction" {
			captured++
			continue
		}
		data, _ := event.Contexts["trace"]["data"].(map[string]any)
		statuses = append(statuses, data["http.response.status_code"])
	}
	return statuses, captured
}

func TestSentryTransactionStatusMatchesResponse(t *testing.T) {
	tests := []struct {
		path   string
		status int
		errors int
	}{
		{"/ok", fiber.StatusCreated, 0},
		{"/direct", fiber.StatusTeapot, 0},
		{"/domain", fiber.StatusUnauthorized, 0},
		{"/unexpected", fiber.StatusInternalServerError, 1},
		{"/panic", fiber.StatusInternalServerError, 1},
	}

	for _, tt := range tests {
		t.Run(strings.TrimPrefix(tt.path, "/"), func(t *testing.T) {
			app, transport := newSentryTestApp(t)

			req := httptest.NewRequestWithContext(t.Context(), fiber.MethodPost, tt.path, http.NoBody)
			if got := sendToSentryTestApp(t, app, req); got != tt.status {
				t.Errorf("response status = %d, want %d", got, tt.status)
			}

			statuses, captured := tracedStatuses(transport.Events())
			if len(statuses) != 1 || statuses[0] != tt.status {
				t.Errorf("traced statuses = %v, want [%d]", statuses, tt.status)
			}
			if captured != tt.errors {
				t.Errorf("captured %d errors, want %d", captured, tt.errors)
			}
		})
	}
}

// The SDK drops the traces of 404s by default, but only if it is told the real
// status. Most of them are bots probing for files.
func TestSentryDropsNotFoundTraces(t *testing.T) {
	app, transport := newSentryTestApp(t)

	req := httptest.NewRequestWithContext(t.Context(), fiber.MethodGet, "/.env", http.NoBody)
	if got := sendToSentryTestApp(t, app, req); got != fiber.StatusNotFound {
		t.Errorf("response status = %d, want %d", got, fiber.StatusNotFound)
	}
	if events := transport.Events(); len(events) != 0 {
		t.Errorf("got %d events, want none", len(events))
	}
}

// The auth endpoints carry credentials and personal data. The SDK masks values
// whose key looks sensitive even when it collects bodies, so the email is what
// proves that the body isn't collected at all.
func TestSentryEventsCarryNoPersonalData(t *testing.T) {
	app, transport := newSentryTestApp(t)

	for _, path := range []string{"/ok", "/unexpected", "/panic"} {
		body := strings.NewReader(`{"email":"body-email","password":"body-password"}`)
		req := httptest.NewRequestWithContext(t.Context(), fiber.MethodPost, path+"?token=query-token", body)
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
		req.Header.Set(fiber.HeaderAuthorization, "Bearer header-token")
		req.Header.Set(fiber.HeaderCookie, "theme=cookie-value")
		sendToSentryTestApp(t, app, req)
	}

	events := transport.Events()
	if len(events) != 5 {
		t.Fatalf("got %d events, want 5", len(events))
	}
	raw, err := json.Marshal(events)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	for _, value := range []string{"body-email", "body-password", "query-token", "header-token", "cookie-value"} {
		if strings.Contains(string(raw), value) {
			t.Errorf("the events contain %s", value)
		}
	}
}
