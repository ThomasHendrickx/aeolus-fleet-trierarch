# The Claude Code cloud probe

`probe.py` runs the real `claude` program against a real cloud environment and keeps what it answered. Its captures settle what [docs/trierarch.md, "Claude Code cloud"](../../docs/trierarch.md#claude-code-cloud) assumes of the program, and what the contract suite's stand-in (`contract/support/fake-claude-code-cloud.ts`) answers.

It uses no fleet and no secret. Its messages are plain sentences, and the hooks it proves are a project's own, which it commits on a branch.

## What it needs

1. A computer whose `claude` program is signed in to claude.ai.
2. A cloud environment on claude.ai, made by a person.
3. A GitHub repository of the probe's own that the cloud environment may read, cloned clean on that computer, in a folder the `claude` program trusts: a start in another folder stops at the trust question. The probe pushes a branch `aeolus-cloud-probe-<time>` to it, with `.claude/settings.json` and one hook script.

## Run it

From the repository root:

```sh
python3 contract/cloud-probe/probe.py --repository <the clone> --push
```

1. Add `--environment <id>` to start in the cloud environment of that id (`env_...`), which the start names in its settings, and `--model <model>` to start with a model: each answers one question below.
2. A start that names no session ends the run: find the session's id on claude.ai/code and run again with `--session <id>`.
3. Run again with `--session <id>` after the session's VM paused, and again after its VM was replaced: it reads the hook lines back and asks the session for the word of its first message.
4. Run once more in a cloud environment that sets `ENABLE_CLAUDEAI_MCP_SERVERS=false`, and compare the two `connectors` captures.

The captures go to `contract/fixtures/claude-code-cloud/<claude version>/<time>/`, one JSON file per step (the command, its standard input, its exit status, what it wrote, how long it took), with `answers.json` naming where each answer is. The login's answer keeps only `loggedIn` and `authMethod`. Check every capture for personal data before it is committed.

## The questions

| # | Question | The step that answers it |
| --- | --- | --- |
| 1 | Does `claude --cloud` start a session with no person at it? | `start`: in a terminal of the probe's own, the first message its last word, as the program starts none without a terminal |
| 2 | Does the start answer the session's id? | `start` |
| 3 | Is `CLAUDE_CODE_REMOTE_SESSION_ID` in the VM the id `claude -p --cloud <id>` takes? | `read-back`: its `printenv` against the id sent to |
| 4 | Do hooks run on the first message and on a message sent with `claude -p --cloud`, with its text? | `read-back`: one `UserPromptSubmit` line per message, with its prompt |
| 5 | Can the model be picked for a cloud session? | `start` with `--model`, and the `SessionStart` line |
| 6 | Does the session start on the branch of the folder? | `read-back`: its branch |
| 7 | Can the start name the cloud environment? | `start` with `--environment`, which names it in the start's settings |
| 8 | After a pause, and after a replaced VM: does a message restore the session, and what is left in the VM? | a run with `--session`: the hook lines still there, and `remembers` |
| 9 | A message sent while the session works: does it wait for the turn's end, or enter the running turn? | `at-work-first`, `at-work-second`, and the order of the hook lines in `read-back-after-work` |
| 10 | How long is a start until the first hook runs? | the first hook line's time against the `start` capture's |
| 11 | Does a session started this way stop to ask for a permission? | `read-back`: it holds the commands' output, or the question |
| 12 | Do the account's connectors reach the session, and does `ENABLE_CLAUDEAI_MCP_SERVERS=false` keep them out? | `connectors`, in both environments |

The probe proves hooks as Claude Code cloud runs a project's. That the aeolus-fleet plugin's own hooks run there needs the plugin installed by the cloud environment's setup script, and is proven by crewing a real ship.
