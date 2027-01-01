# Where each of the 15 changeable settings goes (D263 point 5)

| Key | Part | Shown as |
| --- | --- | --- |
| `harness.claude.model` | Agents, Model | a choice from the allowed models |
| `workspace.start_min_free_gib` | Agents, Limits | "2 GB" |
| `limits.claude_worker_min_free` | Advanced | "4 GB", never bytes |
| `liveness.monitor_max_s` | Advanced | "2 hours" |
| `liveness.no_progress_s` | Advanced | "2 minutes" |
| `liveness.tool_long_s` | Advanced | "10 minutes" |
| `server.read_only` | Server | a switch, "Read only" |
| `token.expires` | Chat connection | "ends on 26 January, 25 days left" |
| `doctor.acknowledge` | Server, all checks | "Seen" beside the warning |
| `console.github_client_id` | GitHub | only when connecting accounts is used |
| `harness.claude.deny_paths` | Advanced | "4 folders", opens |
| `harness.claude.worker_mcp_deny` | Advanced | "9 connectors", opens |
| `dashboard.redact_extra` | Advanced | "Add", opens |
| `harness.claude.lang` | Advanced | as it is |
| `console.agent_workspaces` | not in the console | a JSON list is not a setting for a page |

The number and the unit are two things: the page takes minutes, hours or GB and writes what the key wants. Classes (free, second yes, sign-in) stay as `SETTINGS-INVENTORY.md` has them.

The steps and hours of `/settings/work` go to Agents, Limits. Language and looks: You. Archives: the list under Projects, the rule for deleting under Server. Adding a worker and machines: hidden until they are more than experimental (D257).
