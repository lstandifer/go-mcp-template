/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Rules for write tools:
//
// Write tools accept only calls arriving from gateway-mcp over mutual TLS
// (fromGateway). They support the gateway's approval preview handshake:
// called with _meta[metaPhase] = "preview", the tool computes the change and
// returns {summary, details, if_match} without mutating anything. The gateway
// displays the summary/details to an approver and forwards if_match on the
// approved call so the write refuses if state changed in between.

const (
	metaPreview  = "ucsf.edu/approval-preview"
	metaPhase    = "ucsf.edu/approval-phase"
	metaIdentity = "ucsf.edu/gateway-identity"
)

// fromGateway reports whether the call arrived over the gateway mTLS listener.
// Unlike viaGateway it ignores the client-settable _meta relay flag.
func fromGateway(req *mcp.CallToolRequest) bool {
	return req != nil && req.Extra != nil && req.Extra.TokenInfo != nil &&
		req.Extra.TokenInfo.Extra[viaField] == "gateway"
}

func isPreview(req *mcp.CallToolRequest) bool {
	if req == nil || req.Params == nil {
		return false
	}
	v, _ := req.Params.Meta[metaPhase].(string)
	return v == "preview"
}

var ticketRE = regexp.MustCompile(`^(CHG|CTASK|INC|RITM|REQ|SCTASK|TASK|PRB)\d{5,}$`)

func checkTicket(number string) (string, error) {
	n := strings.ToUpper(strings.TrimSpace(number))
	if n == "" {
		return "", errors.New("ticket is required: give the ServiceNow ticket for this change (e.g. CHG0012345), or open one first")
	}
	if !ticketRE.MatchString(n) {
		return "", fmt.Errorf("ticket %q is not a ServiceNow number such as CHG0012345 or INC0012345", number)
	}
	return n, nil
}

// callerIdentity extracts "source:user" from the gateway's identity token.
// Only trust this after verifying fromGateway(req).
func callerIdentity(req *mcp.CallToolRequest) string {
	if req == nil || req.Params == nil {
		return ""
	}
	token, _ := req.Params.Meta[metaIdentity].(string)
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var c struct {
		Sub string `json:"sub"`
		Src string `json:"src"`
	}
	if json.Unmarshal(data, &c) != nil || c.Sub == "" {
		return ""
	}
	return c.Src + ":" + strings.ToLower(c.Sub)
}

// writeArgs are common arguments for write tools that require a ticket,
// reason, optional UTC change window, and gateway approval if_match token.
type writeArgs struct {
	Ticket      string `json:"ticket" jsonschema:"The ServiceNow ticket for this change, e.g. CHG0012345 or INC0012345. Approvers see it."`
	Reason      string `json:"reason" jsonschema:"Why the change is needed. Approvers see it."`
	WindowStart string `json:"window_start,omitempty" jsonschema:"UTC, e.g. 2026-01-31T22:00:00Z. Before this time nothing is changed."`
	WindowEnd   string `json:"window_end,omitempty" jsonschema:"UTC. From this time onward nothing is changed."`
	IfMatch     string `json:"if_match,omitempty" jsonschema:"Set by the gateway from its preview. Leave empty when calling directly."`
}

type changeWindow struct{ start, end time.Time }

func parseChangeWindow(start, end string) (changeWindow, error) {
	parse := func(name, v string) (time.Time, error) {
		if v = strings.TrimSpace(v); v == "" {
			return time.Time{}, nil
		}
		for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04"} {
			if t, err := time.Parse(layout, v); err == nil {
				return t.UTC(), nil
			}
		}
		return time.Time{}, fmt.Errorf("%s %q is not a UTC time such as 2026-01-31T22:00:00Z", name, v)
	}
	var w changeWindow
	var err error
	if w.start, err = parse("window_start", start); err != nil {
		return w, err
	}
	if w.end, err = parse("window_end", end); err != nil {
		return w, err
	}
	if !w.start.IsZero() && !w.end.IsZero() && !w.start.Before(w.end) {
		return w, errors.New("window_start must be before window_end")
	}
	return w, nil
}

func (w changeWindow) String() string {
	at := func(t time.Time, none string) string {
		if t.IsZero() {
			return none
		}
		return t.Format("2006-01-02 15:04:05 UTC")
	}
	if w.start.IsZero() && w.end.IsZero() {
		return "none: it may run as soon as it is approved"
	}
	return at(w.start, "any time") + " to " + at(w.end, "any time")
}

func (w changeWindow) check(now time.Time, preview bool) error {
	early := !w.start.IsZero() && now.Before(w.start) && !preview
	late := !w.end.IsZero() && !now.Before(w.end)
	if early || late {
		return fmt.Errorf("outside the change window (%s; it is %s): nothing was changed", w, now.UTC().Format("2006-01-02 15:04:05 UTC"))
	}
	return nil
}

func (w *writeArgs) check(gateway, preview bool, tool string) (changeWindow, error) {
	if !gateway {
		return changeWindow{}, errors.New(tool + " only runs when called through gateway-mcp")
	}
	var err error
	if w.Ticket, err = checkTicket(w.Ticket); err != nil {
		return changeWindow{}, err
	}
	if w.Reason = strings.TrimSpace(w.Reason); w.Reason == "" {
		return changeWindow{}, errors.New("reason is required: say why the change is needed")
	}
	window, err := parseChangeWindow(w.WindowStart, w.WindowEnd)
	if err != nil {
		return window, err
	}
	return window, window.check(time.Now(), preview)
}
