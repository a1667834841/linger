import { teamHubData } from "@/features/teamhub/teamhub-api";
import type { TeamHubClient } from "@/features/teamhub/teamhub-client";
import type { TeamHubMessage } from "@/features/teamhub/teamhub-types";

import type { McpAppToolResult } from "./mcp-app-bridge";

/**
 * Runs one App action against the Message that hosts the App. TeamHub checks the
 * caller, the Message, its confirmed card, and the current catalog again, so
 * this carries only the tool and its arguments. The frame owns the signal, so
 * unmounting the App aborts a call that is still in flight.
 */
export function callMcpAppTool(
  client: TeamHubClient,
  message: TeamHubMessage,
  name: string,
  toolArguments: Record<string, unknown>,
  signal: AbortSignal,
): Promise<McpAppToolResult> {
  return teamHubData(
    client.api.POST(
      "/v0/rooms/{roomId}/messages/{messageId}/mcp-app/tool-calls",
      {
        body: { arguments: toolArguments, name },
        params: { path: { messageId: message.id, roomId: message.room_id } },
        signal,
      },
    ),
  );
}
