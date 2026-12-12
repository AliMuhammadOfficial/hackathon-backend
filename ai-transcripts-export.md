# Sending your AI transcripts

We want to see how people actually build with AI: what you ask, how you steer, where you get stuck. Send every AI session you used for the task, as it is. Transcripts don't affect your score, so there's no point tidying them up. We use them internally and don't publish them.

**Start now:** some tools only keep a conversation if you export it before you close it.

## What to send

- Every session you used for the task: coding agents, chat apps, all of it.
- **Only sessions about the task.** Anything personal stays out: you pick what to send, and we only want the hackathon work. Easiest is to keep the hackathon in its own project folder and its own chats from now on, and ask personal questions elsewhere.
- Raw and complete. Don't edit, shorten or drop task sessions, with two exceptions: remove secrets (see below), and if a task chat has personal messages in it, cut those messages out.
- One folder, `ai-transcripts/`, zipped, with the tool's name at the start of each file name, for example `claude-code-1.jsonl`, `cursor-3.md`.
- Upload it to [upload link] by 19:12. **Don't commit it to your repo:** transcripts often contain things that shouldn't be in a repository.

## How to export

**Claude Code.** Every session is saved automatically as a JSONL file in `~/.claude/projects/<your-project-folder>/`. On Windows, look in `%USERPROFILE%\.claude\projects\`. Copy the `.jsonl` files from your hackathon project's folder only, including the `subagents/` folders inside session folders if there are any. Other folders there are your other projects.

**Codex CLI.** Every session is saved automatically as `~/.codex/sessions/2026/12/12/rollout-*.jsonl`. That folder holds every Codex session from today, not just this project, so don't copy it whole. The first line of each file has the folder the session ran in; run this from your project folder to copy only the sessions that ran there:

```bash
mkdir -p ai-transcripts
for f in ~/.codex/sessions/2026/12/12/*.jsonl; do
  head -1 "$f" | grep -qF "$PWD" && cp "$f" ai-transcripts/
done
```

**Gemini CLI.** Before you end each session, run `/chat share gemini-1.json` (any name works). This saves the whole conversation to a file.

**Cursor.** For each chat: open it, click the context menu, choose **Export Chat** and save the `.md` file.

**Chat apps** (Claude, ChatGPT, Gemini and others). Export the conversation as a file if the app lets you. If not, copy the whole conversation into a `.md` file. Please don't send public share links.

**Anything else.** Use the tool's export. If there isn't one, copy the conversation into a `.md` file and note which tool it came from.

## Remove secrets

Transcripts often contain your Twelve Data API key, the eval token and other keys. Before you upload, search the folder and replace them with `REDACTED`:

```bash
grep -rnE "apikey|api_key|Bearer|token" ai-transcripts/
```

Remove secrets only. Leave everything else as it is, including mistakes and dead ends: those are the interesting part.
