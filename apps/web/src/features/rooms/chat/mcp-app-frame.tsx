import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";

import { useT } from "@/i18n/use-translation";

import { chatMessages } from "./chat.messages";
import {
  hostedMcpAppDocument,
  McpAppBridge,
  type McpAppPhase,
  type McpAppToolResult,
} from "./mcp-app-bridge";

const minimumFrameHeight = 48;
const maximumFrameHeight = 4000;
const handshakeTimeoutMs = 10_000;

/**
 * The context an App reads at handshake time, shaped as the MCP Apps extension
 * states it: a light or dark theme, the inline display mode this panel gives it,
 * and the box the App may grow into.
 */
function hostContext(): Record<string, unknown> {
  const root =
    typeof document === "undefined" ? null : document.documentElement;
  const theme = root?.dataset.theme === "dark" ? "dark" : "light";
  return {
    theme,
    displayMode: "inline",
    availableDisplayModes: ["inline"],
    containerDimensions: { maxHeight: maximumFrameHeight, maxWidth: 704 },
    locale: root?.lang || "en",
    platform: "web",
    userAgent: "Linger",
  };
}

/**
 * One MCP App inside a Message. The App's HTML is its own document: it runs in a
 * single sandboxed frame, under the host policy, and reaches the world only
 * through the bridge this component wires up.
 */
export function McpAppFrame({
  html,
  title,
  interactive,
  toolInput,
  toolResult,
  insertDraft,
  callTool,
}: {
  html: string;
  title: string;
  interactive: boolean;
  toolInput: Record<string, unknown>;
  toolResult: McpAppToolResult;
  insertDraft: (text: string) => boolean;
  callTool: (
    name: string,
    toolArguments: Record<string, unknown>,
    signal: AbortSignal,
  ) => Promise<McpAppToolResult>;
}) {
  const t = useT();
  const frameRef = useRef<HTMLIFrameElement>(null);
  const hostRef = useRef<HTMLDivElement>(null);
  const bridgeRef = useRef<McpAppBridge | null>(null);
  const [height, setHeight] = useState(minimumFrameHeight);
  const [failed, setFailed] = useState(false);
  const [phase, setPhase] = useState<McpAppPhase>("closed");
  // A different App document, or a change in what this viewer may do, is a new
  // conversation with the App: the frame is replaced, since an initialized App
  // cannot handshake twice.
  const [frameGeneration, setFrameGeneration] = useState(0);
  const frameIdentity = useRef({ html, interactive });
  // Each frame is a script-running document. Create it only when it nears the
  // viewport, so a long history does not start every App at once.
  const [nearViewport, setNearViewport] = useState(
    () => typeof IntersectionObserver === "undefined",
  );

  useEffect(() => {
    const host = hostRef.current;
    if (nearViewport || !host || typeof IntersectionObserver === "undefined") {
      return;
    }
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          observer.disconnect();
          setNearViewport(true);
        }
      },
      { root: scrollingAncestor(host), rootMargin: "600px 0px" },
    );
    observer.observe(host);
    return () => observer.disconnect();
  }, [nearViewport]);

  useEffect(() => {
    if (
      frameIdentity.current.html === html &&
      frameIdentity.current.interactive === interactive
    ) {
      return;
    }
    frameIdentity.current = { html, interactive };
    setFrameGeneration((generation) => generation + 1);
    setPhase("closed");
    // A new document may work where the previous one failed, from a timeout or
    // a policy the App no longer needs.
    setFailed(false);
  }, [html, interactive]);

  // Parsed on mount, not on render: the App document is inert until now.
  const source = useMemo(
    () => (nearViewport && !failed ? hostedMcpAppDocument(html) : null),
    [failed, html, nearViewport],
  );

  const onSize = useCallback(
    (size: { height: number; width: number | null }) => {
      if (size.height > 0) {
        setHeight(Math.max(minimumFrameHeight, size.height));
      }
    },
    [],
  );

  // The bridge outlives renders, so its options are read from the newest props.
  const latest = useRef({
    callTool,
    insertDraft,
    onSize,
    toolInput,
    toolResult,
  });
  latest.current = { callTool, insertDraft, onSize, toolInput, toolResult };

  // A layout effect, so the listener exists before the frame's own script runs:
  // a browser starts the srcdoc document only after this commit returns, and an
  // App posts `ui/initialize` as its first statement. The bridge stays with
  // this frame element: a reload keeps the same WindowProxy, so the new
  // document's own `ui/initialize` starts a new bridge session, aborting the
  // previous call and dropping its late answer.
  useLayoutEffect(() => {
    if (!source) return;
    let timer: number | undefined;
    const armHandshakeTimeout = () => {
      if (timer !== undefined) window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        if (bridge.phase !== "ready") {
          bridge.close();
          setFailed(true);
        }
      }, handshakeTimeoutMs);
    };
    const bridge = new McpAppBridge({
      callTool: (name, toolArguments, signal) =>
        latest.current.callTool(name, toolArguments, signal),
      hostContext,
      insertDraft: (text) => latest.current.insertDraft(text),
      interactive,
      onPhase: (next) => {
        setPhase(next);
        if (next === "waiting_initialize") setFailed(false);
        if (next === "waiting_initialize" || next === "waiting_initialized") {
          armHandshakeTimeout();
        }
      },
      onSize: (size) => latest.current.onSize(size),
      target: () => frameRef.current?.contentWindow ?? null,
      toolInput: latest.current.toolInput,
      toolResult: latest.current.toolResult,
    });
    bridgeRef.current = bridge;
    const onMessage = (event: MessageEvent) => bridge.accept(event);
    window.addEventListener("message", onMessage);
    armHandshakeTimeout();
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      window.removeEventListener("message", onMessage);
      bridge.close();
      if (bridgeRef.current === bridge) bridgeRef.current = null;
    };
  }, [frameGeneration, interactive, source]);

  // The App follows the app's theme while it stays open.
  useEffect(() => {
    if (phase !== "ready") return;
    const root = document.documentElement;
    const observer = new MutationObserver(() =>
      bridgeRef.current?.sendHostContext(),
    );
    observer.observe(root, { attributeFilter: ["class", "data-theme"] });
    return () => observer.disconnect();
  }, [phase]);

  // A frame that loads above the visible area grows the content under it; keep
  // what the reader is looking at in place, as the timeline turns browser
  // scroll anchoring off.
  const renderedHeightRef = useRef(height);
  useLayoutEffect(() => {
    const delta = height - renderedHeightRef.current;
    renderedHeightRef.current = height;
    const host = hostRef.current;
    if (!delta || !host) return;
    const scroller = scrollingAncestor(host);
    if (!scroller) return;
    const previousBottom = host.getBoundingClientRect().bottom - delta;
    if (previousBottom <= scroller.getBoundingClientRect().top) {
      scroller.scrollTop += delta;
    }
  }, [height]);

  return (
    <div
      className="group relative my-2 max-w-full"
      data-mcp-app=""
      ref={hostRef}
      style={{ width: "var(--chat-card-width)" }}
    >
      {source ? (
        <iframe
          className="block w-full rounded-xl border border-app-border bg-app-surface shadow-[var(--chat-card-shadow)]"
          data-mcp-app-frame=""
          key={frameGeneration}
          ref={frameRef}
          sandbox="allow-scripts"
          srcDoc={source}
          style={{ height: height + 2 }}
          title={title}
        />
      ) : (
        <div
          className="w-full rounded-xl border border-app-border bg-app-surface px-4 py-3 text-sm text-app-text-muted shadow-[var(--chat-card-shadow)]"
          data-mcp-app-placeholder=""
          role="note"
          style={failed ? undefined : { height: height + 2 }}
        >
          {failed ? t(chatMessages.mcpAppUnavailable) : null}
        </div>
      )}
    </div>
  );
}

function scrollingAncestor(element: HTMLElement) {
  for (
    let parent = element.parentElement;
    parent;
    parent = parent.parentElement
  ) {
    const { overflowY } = getComputedStyle(parent);
    if (overflowY === "auto" || overflowY === "scroll") return parent;
  }
  return null;
}
