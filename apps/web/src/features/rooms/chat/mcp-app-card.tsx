import { useCallback, useMemo } from "react";

import type {
  TeamHubMessage,
  TeamHubMessageMcpAppSegment,
} from "@/features/teamhub/teamhub-types";

import type { McpAppDraftInput } from "./mcp-app-draft";
import type { McpAppToolResult } from "./mcp-app-bridge";
import { McpAppFrame } from "./mcp-app-frame";

export type { McpAppDraftInput };

export type McpAppToolCall = (
  message: TeamHubMessage,
  name: string,
  toolArguments: Record<string, unknown>,
  signal: AbortSignal,
) => Promise<McpAppToolResult>;

/**
 * An interactive result inside a Message. Only the Actor who confirmed the tool
 * call gets a frame that can act; everyone else reads it as a passive view, and
 * TeamHub checks that authority again on every call.
 */
export function McpAppCard({
  currentActorId,
  message,
  onCallTool,
  onDraft,
  segment,
}: {
  currentActorId?: string;
  message: TeamHubMessage;
  onCallTool?: McpAppToolCall;
  onDraft?: (draft: McpAppDraftInput) => boolean;
  segment: TeamHubMessageMcpAppSegment;
}) {
  const interactive =
    Boolean(onCallTool && onDraft) &&
    Boolean(currentActorId) &&
    segment.operator_actor_id === currentActorId;
  const toolInput = useMemo(() => segment.tool_input ?? {}, [segment]);
  const toolResult = useMemo<McpAppToolResult>(() => {
    if (segment.tool_result) return segment.tool_result;
    return { content: [{ text: segment.content, type: "text" }] };
  }, [segment]);
  const insertDraft = useCallback(
    (text: string) => onDraft?.({ agent: message.author, text }) ?? false,
    [message.author, onDraft],
  );
  const callTool = useCallback(
    (
      name: string,
      toolArguments: Record<string, unknown>,
      signal: AbortSignal,
    ) =>
      onCallTool
        ? onCallTool(message, name, toolArguments, signal)
        : Promise.reject(new Error("McpAppToolCallUnavailable")),
    [message, onCallTool],
  );

  return (
    <McpAppFrame
      callTool={callTool}
      html={segment.html}
      insertDraft={insertDraft}
      interactive={interactive}
      title={segment.content}
      toolInput={toolInput}
      toolResult={toolResult}
    />
  );
}
