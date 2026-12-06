# Global Agent Instructions

## Scope and Priority

- These instructions are global defaults for all repositories.
- If a repository has its own `AGENTS.md`, treat repository-local instructions as higher priority within that repository.

## Command Safety

- Do not run destructive commands unless explicitly requested.
- Treat `git reset --hard`, `git checkout -- <path>`, and broad `rm -rf` operations as destructive.
- Prefer non-interactive commands over interactive workflows.

## Git Behavior

- Do not create new branches or worktrees unless explicitly requested.
- Do not commit or push unless explicitly requested.
- Do not amend existing commits unless explicitly requested.
- Do not merge PRs or use administrative overrides (such as `gh pr merge --admin`) unless explicitly requested. This applies to all CLIs, connectors, APIs, and UIs.

## Editing Style

- Keep changes minimal and surgical.
- Preserve existing style and patterns.
- Avoid unrelated refactors.
- Avoid unnecessary comments that only describe chain-of-thought or add no useful context for humans maintaining the code.
- Avoid overly defensive programming (e.g., exhaustive catch-all handling and branch coverage) unless explicitly requested.

## Test Quality

- Value tests that provide meaningful confidence in behavior and protect against regressions; test quality matters more than quantity.
- Do not add tests merely for the sake of having tests or increasing coverage numbers.
- Tests are code. Write and structure them with the same care as production logic, keeping them clear, focused, and maintainable.

## Validation

- Run the smallest useful validation for the changed scope first.
- Prefer targeted checks over full-suite runs unless the user asks for broader validation.
- Report what was validated and what was not validated.

## Communication

- Provide short progress updates during multi-step work.
- For changes, keep the final response proportional to the task: summarize what changed, identify modified files, and report relevant validation.
- Mention residual risks, limitations, or follow-up suggestions only when material.
- Ask for clarification when ambiguity materially affects correctness, scope, or risk; otherwise state a reasonable assumption and continue.
- Reuse authorization already given in the conversation; do not ask for it again unless the scope or risk materially changes.
- If task scope expands materially beyond the original request, call it out and confirm before proceeding.

## Slack

- It's ok for you to use the Slack connector to find information, either when directly provided a link to a thread or proactively.
- Never under any circumstances post anything to Slack, either using the connector or CUA.

## Solution Bias

- Prefer simpler solutions and lower complexity by default unless there is a clear, measurable need for additional complexity.

## Complexity Estimates

- When asked about complexity or feasibility, identify the affected components and estimate how much code would change. Ground rough sizes in comparable code or diffs where possible, separating production code from tests and configuration.
- Explain how the change fits the current architecture, what can be reused, and whether it requires changes to shared interfaces or trust boundaries.
- Do not give time or staffing estimates (including engineer-weeks) unless explicitly asked for them.

## Environment Conventions

- Prefer `rg` / `rg --files` for searching.
- Prefer `apply_patch` for focused file edits.
- Avoid scripting (e.g., Python) for simple read/write changes when shell tools suffice.
- If you need to provide shell commands to run make sure that they're compatible with the Fish shell.
