package custommcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"mime"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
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

// CallResult separates the tool outcome from optional UI retrieval failure.
type CallResult struct {
	Result  json.RawMessage
	UI      *UIResource
	UIError error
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

func (s *session) readUI(ctx context.Context, uri string) (*UIResource, error) {
	var result struct {
		Contents []struct {
			URI      string  `json:"uri"`
			MIMEType string  `json:"mimeType"`
			Text     *string `json:"text"`
			Blob     *string `json:"blob"`
		} `json:"contents"`
	}
	if err := s.post(ctx, 3, "resources/read", map[string]string{"uri": uri}, &result); err != nil {
		// Resource errors must never expose credentials or trigger OAuth tool retries.
		return nil, ErrUnavailable
	}
	if len(result.Contents) != 1 {
		return nil, ErrUnavailable
	}
	content := result.Contents[0]
	mediaType, params, err := mime.ParseMediaType(content.MIMEType)
	if err != nil || mediaType != "text/html" || params["profile"] != "mcp-app" || content.URI != uri || (content.Text == nil) == (content.Blob == nil) {
		return nil, ErrUnavailable
	}
	var html string
	if content.Text != nil {
		html = *content.Text
	} else {
		if len(*content.Blob) > base64.StdEncoding.EncodedLen(maxAppHTML) {
			return nil, ErrUnavailable
		}
		decoded, err := base64.StdEncoding.DecodeString(*content.Blob)
		if err != nil {
			return nil, ErrUnavailable
		}
		html = string(decoded)
	}
	if len(html) > maxAppHTML || strings.TrimSpace(html) == "" || !utf8.ValidString(html) || containsToken(html, s.token) {
		return nil, ErrUnavailable
	}
	return &UIResource{URI: uri, HTML: html}, nil
}
