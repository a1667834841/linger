import { useMemo, useRef, useState } from "react";

import type { TeamHubClient } from "@/features/teamhub/teamhub-client";
import type {
  TeamHubActorRef,
  TeamHubMessage,
} from "@/features/teamhub/teamhub-types";

import type { McpAppDraftInput } from "./mcp-app-card";
import type { McpAppToolResult } from "./mcp-app-bridge";
import { callMcpAppTool } from "./mcp-app-tools";
import type { MessageComposerHandle } from "./message-composer";

export function useRoomMessageInteractions(input: {
  client: TeamHubClient;
  currentActorId?: string;
  mentionOptions: TeamHubActorRef[];
  roomId: string;
  tenantId: string;
}) {
  const composerRef = useRef<MessageComposerHandle>(null);
  const scopeKey = `${input.tenantId}\u0000${input.roomId}`;
  const [contextSelection, setContextSelection] = useState<{
    messages: TeamHubMessage[];
    scopeKey: string;
  }>({ messages: [], scopeKey });
  if (contextSelection.scopeKey !== scopeKey) {
    setContextSelection({ messages: [], scopeKey });
  }
  const selectedContextMessages =
    contextSelection.scopeKey === scopeKey ? contextSelection.messages : [];

  const actions = useMemo(() => {
    function updateContextSelection(
      update: (current: TeamHubMessage[]) => TeamHubMessage[],
    ) {
      setContextSelection((current) => {
        // An old send completion must not touch the next Room's draft context.
        if (current.scopeKey !== scopeKey) return current;
        const messages = update(current.messages);
        if (
          messages.length === current.messages.length &&
          messages.every(
            (message, index) => message === current.messages[index],
          )
        ) {
          return current;
        }
        return { messages, scopeKey };
      });
    }

    function replyToMessage(message: TeamHubMessage) {
      updateContextSelection(() => [message]);
      if (
        input.mentionOptions.some((actor) => actor.id === message.author.id) &&
        message.author.id !== input.currentActorId
      ) {
        composerRef.current?.insertMention(message.author);
      } else {
        composerRef.current?.focus();
      }
    }

    /**
     * Runs one App action against the Message that hosts the App. TeamHub
     * checks the caller, the App Message, its confirmed decision, and the
     * current catalog again, so this client-side gate is only about offering
     * the control at all.
     */
    function runMcpAppTool(
      message: TeamHubMessage,
      name: string,
      toolArguments: Record<string, unknown>,
      signal: AbortSignal,
    ): Promise<McpAppToolResult> {
      return callMcpAppTool(input.client, message, name, toolArguments, signal);
    }

    /**
     * Adds an App's text to the draft in this Room's composer, under the source
     * Agent's mention. The draft keeps what the person already wrote and staged.
     */
    function insertMcpAppDraft(draft: McpAppDraftInput) {
      if (!input.mentionOptions.some((actor) => actor.id === draft.agent.id)) {
        return false;
      }
      return composerRef.current?.insertMcpAppMessage(draft) ?? false;
    }

    return {
      callMcpAppTool: runMcpAppTool,
      clearContext: (messageIds?: readonly string[]) =>
        updateContextSelection((current) => {
          if (messageIds === undefined) return [];
          const cleared = new Set(messageIds);
          return current.filter((message) => !cleared.has(message.id));
        }),
      composerRef,
      insertMcpAppDraft,
      mentionAuthor: (actor: TeamHubActorRef) =>
        composerRef.current?.insertMention(actor),
      removeContext: (messageId: string) =>
        updateContextSelection((current) =>
          current.filter((message) => message.id !== messageId),
        ),
      replyToMessage,
    };
  }, [scopeKey, input.client, input.currentActorId, input.mentionOptions]);
  return { ...actions, selectedContextMessages };
}
