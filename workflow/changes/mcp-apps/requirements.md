# Minimal MCP Apps support

## Goal

Show an interactive MCP App in a Room or Thread after a human confirms a custom
Streamable HTTP MCP tool. Keep ordinary text clients and Agent history useful.

## Scope

- Negotiate the MCP Apps extension and respect model/app tool visibility.
- Read the declared UI resource once in the successful tool call's session.
- Persist a TeamHub-authored snapshot linked to its confirmation card.
- Render the snapshot in a lazy, script-only sandbox with a host-owned CSP.
- Let only the confirming connection owner call currently app-visible tools.
- Append plain user text and the source Agent mention to the correct composer,
  preserving its draft and attachments without sending automatically.
- Cancel pending browser requests on teardown or a new App session, and discard
  late responses. Cancellation does not prove an upstream write was undone.

Additional transports, arbitrary resource reads, external links, model-context
updates, and stronger server-side rate limiting/idempotency are outside this slice.

## Acceptance

Exercise confirmation, snapshot persistence, fresh message reads, interactive tool
calls, read-only viewers, Thread membership, draft preservation, and reloads.
Validate both Windows and macOS user journeys against the recorded source revision.
Unit tests and component probes do not replace database or full-service evidence.
Keep the pull request in draft until required checks and acceptance are complete.
Use the same pull request for subsequent fixes.

## Applicable lessons

The delivery workflow and lessons in the primary checkout were read before this
review. This change applies their requirements to verify cross-message identity,
review actual delegated code and evidence, and distinguish passed, failed, and
blocked checks. In particular, the App message ID must not be mistaken for its
confirmation card ID. A system security block is not a passing test or a proven
false positive.
