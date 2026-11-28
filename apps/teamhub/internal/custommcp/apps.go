package custommcp

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

const appMIMEType = "text/html;profile=mcp-app"
const maxAppHTML = 2 << 20

// ToolMeta retains the UI declaration from the authorized tool catalog.
type ToolMeta struct {
	UI                *ToolUI `json:"ui,omitempty"`
	LegacyResourceURI string  `json:"ui/resourceUri,omitempty"`
}

// ToolUI declares a resource and the callers allowed to discover and invoke it.
type ToolUI struct {
	ResourceURI string   `json:"resourceUri,omitempty"`
	Visibility  []string `json:"visibility"`
}

// ModelVisible reports whether the tool may be discovered or invoked by an Agent.
func (tool Tool) ModelVisible() bool {
	return tool.Meta == nil || tool.Meta.UI == nil || tool.Meta.UI.Visibility == nil || slices.Contains(tool.Meta.UI.Visibility, "model")
}

// AppVisible reports whether an interactive App may offer the tool. A tool that
// declares no UI is not an App capability; a tool that declares visibility must
// name "app".
func (tool Tool) AppVisible() bool {
	if tool.resourceURI() == "" {
		return false
	}
	return tool.Meta.UI == nil || tool.Meta.UI.Visibility == nil || slices.Contains(tool.Meta.UI.Visibility, "app")
}

func (tool Tool) resourceURI() string {
	if tool.Meta == nil {
		return ""
	}
	if tool.Meta.UI != nil && tool.Meta.UI.ResourceURI != "" {
		return tool.Meta.UI.ResourceURI
	}
	return tool.Meta.LegacyResourceURI
}

func validResourceURI(uri string) bool {
	parsed, err := url.Parse(uri)
	return err == nil && strings.HasPrefix(uri, "ui://") && len(uri) > 5 && len(uri) <= 2048 && parsed.User == nil && !strings.ContainsFunc(uri, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
}

func (tool Tool) validUI(token string) bool {
	if tool.Meta == nil {
		return true
	}
	for _, uri := range []string{tool.resourceURI(), tool.Meta.LegacyResourceURI} {
		if uri != "" && (!validResourceURI(uri) || containsToken(uri, token)) {
			return false
		}
	}
	if tool.Meta.UI != nil {
		for _, visibility := range tool.Meta.UI.Visibility {
			if visibility != "model" && visibility != "app" {
				return false
			}
		}
	}
	return true
}

// CallResult is a tool outcome with the optional App resource read from the
// same session. UI is nil when the tool declares none or its resource could not
// be used, which never changes the tool outcome.
type CallResult struct {
	Result json.RawMessage
	UI     *UIResource
}

// UIResource is an untrusted HTML snapshot, never executable outside a sandbox.
// The minimal host applies its restrictive CSP and grants no resource permissions.
type UIResource struct {
	URI  string
	HTML string
}

func responseLimit(method string) int {
	if method == "resources/read" {
		return 6*maxAppHTML + (64 << 10)
	}
	return maxResponse
}

// appResourceSkipped explains why a declared App resource was discarded. Only
// the stable reason reaches a log: the HTML, credentials and third-party text
// stay out of it.
type appResourceSkipped struct{ reason string }

func (skip *appResourceSkipped) Error() string { return "mcp app resource skipped: " + skip.reason }

func skipAppResource(reason string) error { return &appResourceSkipped{reason: reason} }

// skipReason names a discarded resource for the log.
func skipReason(err error) string {
	var skip *appResourceSkipped
	if errors.As(err, &skip) {
		return skip.reason
	}
	return "unavailable"
}

// readUI reads the single HTML resource a tool declared. Every failure returns
// a reason only: a resource error must never expose credentials, and it must
// never make the caller retry a tool that already ran.
func (s *session) readUI(ctx context.Context, uri string) (*UIResource, error) {
	var reply json.RawMessage
	if err := s.post(ctx, 3, "resources/read", map[string]string{"uri": uri}, &reply); err != nil {
		// The read has its own deadline, so an elapsed context names the timeout
		// even though the transport reports one unavailable-server error.
		if ctx.Err() != nil {
			return nil, skipAppResource("timeout")
		}
		if errors.Is(err, ErrUnauthorized) {
			return nil, skipAppResource("unauthorized")
		}
		return nil, skipAppResource("unavailable")
	}
	// The token is checked in the raw reply, so metadata that decoding drops
	// cannot carry it into a stored snapshot.
	if replyContainsToken(reply, s.token) {
		return nil, skipAppResource("token_leak")
	}
	var result struct {
		Contents []struct {
			URI      string  `json:"uri"`
			MIMEType string  `json:"mimeType"`
			Text     *string `json:"text"`
			Blob     *string `json:"blob"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(reply, &result); err != nil {
		return nil, skipAppResource("invalid_reply")
	}
	if len(result.Contents) != 1 {
		return nil, skipAppResource("content_count")
	}
	content := result.Contents[0]
	mediaType, params, err := mime.ParseMediaType(content.MIMEType)
	if err != nil || mediaType != "text/html" || params["profile"] != "mcp-app" {
		return nil, skipAppResource("mime_mismatch")
	}
	if content.URI != uri {
		return nil, skipAppResource("uri_mismatch")
	}
	if content.Text == nil || content.Blob != nil {
		// Only inline HTML text is understood; a blob would need decoding the
		// snapshot builder cannot verify.
		return nil, skipAppResource("unsupported_encoding")
	}
	html := *content.Text
	if len(html) > maxAppHTML {
		return nil, skipAppResource("too_large")
	}
	if strings.TrimSpace(html) == "" {
		return nil, skipAppResource("empty")
	}
	if containsToken(html, s.token) {
		return nil, skipAppResource("token_leak")
	}
	return &UIResource{URI: uri, HTML: html}, nil
}
