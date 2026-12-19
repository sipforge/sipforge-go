# SipForge

SipForge is an independent SIP signaling library for Go. The approved
architecture targets Go 1.25 or later and uses shared buffers with explicit
ownership. The project is in the implementation planning stage and is licensed
under MIT. See the [architecture](docs/architecture.md) and [license](LICENSE).

## Project documents

- [Implementation roadmap](docs/roadmap.md)
- [Handoff specifications](handoff/README.md)
- [Requirement coverage](docs/coverage.md)
- [Engineering instructions](AGENTS.md)

## Codex implementation workflow

Project settings live in [`.codex/config.toml`](.codex/config.toml). The four
custom roles are defined in [`.codex/agents/`](.codex/agents/). Codex loads the
project configuration in a trusted workspace. See the
[Codex subagents documentation](https://developers.openai.com/codex/subagents).

Use AGENTS.md for the default OpenSpec workflow. For an explicitly authorized
continuous run, open a Codex session in the project directory and use the prompt
below to invoke the [coordinator workflow](COORDINATOR.md).

```text
Read COORDINATOR.md and implement the approved SipForge roadmap.
I authorize local implementation, testing, review, and OpenSpec sync and
archive for completed changes. Continue across changes when the Definition
of Done gates pass. Ask before committing, pushing, merging, or taking
other external actions.
```

## Roles

| Role | Model | Effort |
| --- | --- | --- |
| Coordinator (primary) | gpt-6.2-sol | high |
| implementer | gpt-6.2-sol | high |
| test-engineer | gpt-6.2-sol | high |
| code-reviewer | gpt-6.3-astra | xhigh |
| protocol-reviewer | gpt-6.3-astra | high |

The config permits up to four subagent threads. Keep one active OpenSpec
change at a time and parallelize independent tasks within it.

If a configured model is unavailable, report the affected role. Update its TOML
only with the maintainer's approval. The coordinator records progress in
`docs/progress.md` during an authorized run so a later session can resume from
the last checkpoint.
