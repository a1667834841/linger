import type { TeamHubActorRef } from "@/features/teamhub/teamhub-types";

/**
 * The text an App asked the person to send, and the Agent whose result it is:
 * the draft credits that Agent with a mention, so the Message says where the
 * text came from once the person sends it.
 */
export interface McpAppDraftInput {
  agent: TeamHubActorRef;
  text: string;
}
