---
title: Tools are listed, offered and called only through the tool surface
summary: "ALWAYS list, offer and call tools only through the single tool surface (registering one-turn tools there with handlers, extending the surface if needed), and end a turn ONLY via toolseam.TurnControl.RequestEnd, honoring each tool's declared terminal kind (NEVER, ALWAYS, POSSIBLY)…"
tags:
  - code
  - review
  - architecture
summaryHash: "sha256-abcc1331d5ef3df5"
---
Every path that lists, offers or calls a tool (provider round tools, MCP tools/list and tools/call, ListSessionTools, InvokeTool) MUST get its answer from the single tool surface package. Never append a tool to a round's list, build a tool list for one surface, or answer a tool call outside the surface's dispatch. A tool that exists only for one turn (submit_result, for example) MUST be registered on that turn through the surface, with its handler. If the surface cannot express what you need, extend the surface, its parity test and its architecture test; do not work around it.

Why: submit_result was appended per round inside the ChatStream loop while MCP built its own tool list, so CLI providers (which only see MCP) never saw it and every pipeline step on Claude Code failed.

### Ending a turn

A turn ends ONLY through `toolseam.TurnControl.RequestEnd`. The ChatStream loop, MCP tools/call and CLI providers honor it the same way. NEVER add another way to end a turn.

* Every ToolDefinition declares a terminal kind: NEVER (default), ALWAYS (ask_user, submit_result), or POSSIBLY (its result decides; `ends_turn` on a result counts only for these, and from any other tool it is a logged tool error).
* A round with an ALWAYS terminal call runs only the terminal calls; every other call gets a neutral "Not executed" result. A POSSIBLY terminal call runs first; the rest run only if it did not end the turn.
* Terminal or possibly terminal calls of two different tools in one round are a conflict: nothing runs, and a repair round offers only those tools. Several calls of the same terminal tool are allowed.
* Invalid input means the tool did not run: the turn continues with a repair round offering only that tool, up to a retry limit. A broken terminal tool or exhausted retries end the turn with a clear reason. A display failure after the tool did its job is a success. A failed NON-terminal tool never ends the turn.
* Once ended, the outcome is fixed: late tool calls get "Not executed" and cannot change it.
* Ask card answer actions (answer, answer and do just this, save answer) are settings for the NEXT turn, not ways to end this one.