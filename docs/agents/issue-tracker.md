# Local Markdown issue tracker

Issues and specs live under `.scratch/`.

## Conventions

- Create one directory per feature under `.scratch/<feature-slug>/`.
- Store the feature spec in `spec.md`.
- Store each ticket in `issues/<NN>-<slug>.md`, numbered from 01.
- Record triage state in a `Status:` line near the top of each issue.
- Append conversation history under a `## Comments` heading.

## Publishing and fetching

When publishing, create the corresponding Markdown file and any
missing directories.

When fetching, read the file identified by its path or issue number.

## Wayfinding

- Store the effort map in `.scratch/<effort>/map.md`.
- Store child tickets in `issues/<NN>-<slug>.md`.
- Record each ticket's question and type using `Type:` with
  research, prototype, grilling, or task.
- Record dependencies using `Blocked by: NN, NN`.
- A ticket becomes unblocked once all dependencies are resolved.
- Select the lowest-numbered open, unblocked, unclaimed ticket.
- Set `Status: claimed` before starting work.
- Append findings under `## Answer` and set `Status: resolved`.
- Add a summary and link to the map's Decisions-so-far section.
