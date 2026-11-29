# MCP Apps implementation

See [requirements](requirements.md) for scope and acceptance. Current progress and
check results belong in the pull request.

## Data and execution

The custom MCP client negotiates the UI extension and retains tool UI metadata.
A confirmed tool call may read one declared HTML resource in the same session,
with a separate five-second resource timeout. A resource failure must not rerun
the tool. HTML is bounded to 2 MiB; stored input and result each have a 256 KiB
budget. Live tool results retain the ordinary transport response budget.

The confirmation result publishes the snapshot in the decision transaction. Its
author is the requesting Agent, its operator is the confirming human, and its
card context points to the confirmation message. Agent history and forwarding
use the segment's text fallback rather than executable HTML.

## Host and authorization

The Web client mounts a single `srcdoc` iframe near the viewport with
`sandbox="allow-scripts"` and a fixed CSP. The bridge validates message source,
handles initialization, input/result delivery, theme, size, and teardown, and
restricts requests to supported methods. A repeated initialization starts a new
session, aborts its predecessor's browser request, and invalidates late replies.

The App tool-call route accepts only a name and arguments. TeamHub resolves the
message and its confirmation card, Room/Thread membership, approving actor,
connection ownership, current revision, and app-visible tool name. It preserves
tool-reported `isError`, `_meta`, and vendor result fields. Unreadable results
after dispatch are reported as uncertain outcomes without automatic retries.

Plain `ui/message` text is appended through the live composer state with a source
Agent mention. It cannot overwrite staged attachments or send the draft itself.

## Verification strategy

- Focused transport, message creation, decision, authorization, and bridge tests.
- Database integration from a real confirmation card through an App tool call,
  including a Thread's parent membership and forbidden tools/viewers.
- Web typecheck, lint, React Doctor, and initial asset budget checks.
- Actual component browser probes for CSP, sandbox, initial handshake, tool and
  draft interaction, reloads, and late responses.
- Full-service Windows and macOS acceptance, with source SHA and retained logs.

No network round trip or filesystem walk is added to the user-message to
`provider_ready` path. UI resource retrieval occurs after the confirmed tool call;
later App actions use their explicit tool-call endpoint.
