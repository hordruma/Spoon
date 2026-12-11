# Adaptive workspace

Spoon adapts the workspace around the work a person is doing and the amount of
room they have right now. It does not assign a person to a fixed neurocognitive
interface type.

## Workspace views

Views change spatial scope without changing project state, agent permissions,
or background execution:

- **Focus** shows one project, one real next action, evidence access, and the
  saved return point.
- **Split** keeps two project states and their next decisions visible side by
  side.
- **Overview** widens the workspace to the whole portfolio at once. It is an
  aperture of the workspace, not a separate screen: evidence, connections,
  activity, and the battery are sibling views reached directly rather than
  through Overview.

Changing views is immediate, reversible, and independent from the working set.
A person can use Focus while several projects continue safely, or Overview
while only one project is permitted to run.

## Independent supports

The following controls can be combined in any configuration:

- persistent resume cards;
- a check before project switching;
- quick capture without leaving the current task;
- smaller first steps;
- time anchors and explicit stopping points;
- emphasized verification;
- plain-language summaries;
- larger interface text;
- reduced nonessential motion;
- quiet status summaries.

The ten support toggles are stored in the encrypted profile database,
separately from project layout and concurrency preferences. Temporary support
proposals state their exact effects, apply only after confirmation, preserve
the current project layout, and keep Undo visible.

## Interaction rules

1. Support may change presentation and pacing, not the difficulty or substance
   of the work.
2. Inferred need can create a suggestion, never a silent permanent preference.
3. Current capacity and long-term preferences are different inputs.
4. A project switch saves the result, unresolved decision, and next action.
5. Every reduced-detail view must retain paths to evidence and the overview.
6. No adaptation is named after a diagnosis or treated as universally helpful.

## Implementation

`internal/desk` implements this model independently of any renderer.
`PortfolioPreferences` persists the view and support toggles; the desk updates
them through `SetAdaptivePreferences` and `SetWorkspacePreferences`. The
presentation (`Presentation`, `AdaptivePresentationWithPreferences`) derives
density, anchoring and verification emphasis from deployment readings and the
portfolio load tier, while the workspace shape (focus / split / overview and
lane count) stays under the person's control. The scheduler and agent
permission model are unchanged by any of it.
