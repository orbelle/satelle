# Writing a request an operator can answer

A request asks a person to choose, and every request waits on someone. Run
both tests below before `satelle request open <id> --class <class> --file <file> --session <session>`.
A request that fails either test is not sent, or is rewritten until it
passes. The body's format and lifecycle are in
`satelle help requests --session <session>`.

## Does it need raising?

Open a request only when all of these hold:

- Nothing the agent can read settles the choice: not the story and its
  criteria, not the repository's principles and constitution
  (`.satelle/principles/`, `.satelle/constitution.md`), and not an earlier
  recorded ruling (answered requests:
  `satelle request list --json --session <session>`).
- It is not a fact the agent can find out, by reading code, running a
  command or checking the record.
- It is not a reversible choice inside the agent's own story: one it can
  make, record in its plan, and change later without the operator.

The request names in `details` what the agent checked: each source it read
and what it said, and why the choice is neither a fact to find out nor a
reversible choice inside its own story. When any of these does not hold, the
agent decides, records the choice and its reason in its own record, and opens
nothing.

## Is it plain to choose?

The operator chooses from the `question`, the `summary`, and each option's
`label` and `cost`. Those fields say what happens in outcomes the operator
sees: what ships, what waits, what breaks, how long. They carry no file
paths, function or flag names, item or request ids, or code. Technical detail
goes only in `details`, which the operator need not read to choose.

`satelle request open --session <session>` warns, naming each field, when an
option class's question, summary, or an option label or cost carries a
backtick, a path with a slash, or an item or request id. The request still
opens. The warning is a floor, not the test: a function name written with no
backtick passes the warning and still fails the test.

## Examples

Fails the needs-raising test:

    {
      "question": "Should the customer export include archived items?",
      "summary": "The export is being built and archived items could go either way.",
      "details": "Not sure what is wanted.",
      "options": [
        {"id": "include", "label": "Include archived items", "cost": "the file grows by about a third"},
        {"id": "leave", "label": "Leave archived items out", "cost": "customers who want them must ask"}
      ],
      "recommended": "leave"
    }

Its details name no check, and the story's criteria may already answer it.

Passes:

    {
      "question": "Should the customer export include archived items?",
      "summary": "Customers will receive this file, and once it is out the choice cannot be taken back.",
      "details": "Checked: the story's criteria say export every item but not whether archived items count; the principles and the constitution say nothing on it; the list of answered requests shows no earlier ruling. It is not a fact to look up: it is what customers should get. It is not reversible within the story: the export is published to customers.",
      "options": [
        {"id": "include", "label": "Include archived items", "cost": "the file grows by about a third"},
        {"id": "leave", "label": "Leave archived items out", "cost": "customers who want them must ask"}
      ],
      "recommended": "leave"
    }

Its details name each check: the criteria, the principles and constitution, an
earlier ruling, a fact to find out, and a reversible choice.

Fails the plain-to-choose test:

    {
      "question": "Should ExportItems in internal/export/export.go skip archived rows?",
      "summary": "The filter for sto_1a2b3c4d decides what the file holds.",
      "details": "The filter reads the archived flag on each row.",
      "options": [
        {"id": "include", "label": "Drop the archived check", "cost": "internal/export/export.go grows a branch"},
        {"id": "leave", "label": "Keep the archived check", "cost": "reopens sto_1a2b3c4d"}
      ],
      "recommended": "leave"
    }

The operator must know the code to choose: a function name, a path and an id
sit in the question, the summary and the options.

Passes:

    {
      "question": "Should archived items appear in the customer export?",
      "summary": "Customers will receive this file; the choice decides whether items they closed appear in it.",
      "details": "ExportItems in internal/export/export.go filters on the archived flag; the story is sto_1a2b3c4d.",
      "options": [
        {"id": "include", "label": "Archived items appear in the export", "cost": "the file grows by about a third; customers see items they closed"},
        {"id": "leave", "label": "Archived items stay out", "cost": "customers who want them must ask"}
      ],
      "recommended": "leave"
    }

The same choice in outcomes the operator sees, with the function, the path and
the id moved into details.
