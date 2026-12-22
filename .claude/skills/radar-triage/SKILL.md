---
name: radar-triage
description: Morning triage of the data platform with Radar. Use when the user asks what broke, why a pipeline failed, where a dataset comes from, which reports a table affects, or wants a morning brief or a draft message/ticket about a data incident. Requires the Radar MCP tools (radar_find, radar_lineage, radar_eta, radar_why, radar_today, radar_impact, radar_ack, radar_note, radar_resolve) and the goui remote shell tools.
---

# Radar triage

Radar answers three questions: *why did this fail exactly*, *where does this data
come from and go*, and *what is broken now and what does it affect*. Start from
the data, not from the pipeline.

## Rules

- Everything is **read-only** except Radar's own incident state. Never rerun,
  cancel or change anything in ADF, Databricks, SSIS or storage.
- A reply may say `needs a login on the remote`: tell the user to run
  `databricks auth login --profile <name>` there. Do not retry.
- Error text is already redacted (no key values, SAS tokens, cards, e-mails).
  Never ask for rows or customer data to "check".
- Drafts (a Teams/Slack message, a Jira ticket) are shown in full and sent or
  created by a person. Never send one yourself.

## Morning brief

1. `radar_today` for today's incidents, worst impact first.
2. For each open incident: `radar_why` with its run id (or read the packet in
   the incident) to get the root, the category and the data involved.
3. `radar_impact` on the failed dataset for the blocked reports and commitments.
4. `radar_eta` on each impacted report that has a due time: ETA, slack, critical
   path.
5. Write a short brief: one block per incident - what broke (one line), why (two
   lines of the log), what it blocks (reports, audience, slack), the next action
   (the runbook), and whether it already recovered. Do not post it anywhere.

## Explain one failure

- Start from the top-level run: `radar_why <run id>`. The last row is the root;
  earlier rows are the containers it came through.
- Say the category in plain words (`copy.sink.dup` = a duplicate key on the
  insert), quote at most the first error line, and name the source and
  destination from the `in`/`out` columns.
- Then the data: `radar_lineage` up from the failed dataset (where it comes
  from) and down (what it blocks), and `radar_impact` for the commitments.
- If a similar incident was resolved before, say how (from its notes).

## Where does this come from / what does this affect

- `radar_find <text>` first: the node key is what every other tool wants.
- Upstream: `radar_lineage {node, direction: "up"}` - the chain back to the
  sources.
- Downstream: `radar_lineage {node, direction: "down"}` and `radar_impact` for
  the reports and commitments.
- The lineage tool returns node keys; the dashboard shows each edge's source
  and confidence, so say when a link is only a suggestion.

## Incident state

`radar_ack`, `radar_note` and `radar_resolve` write only to Radar's incident
log. When you can write, use them for acknowledge, annotate or close, and put
the Jira key in `resolve` when there is one. They take the hub's lock: while
`goui radar serve` is running they are refused, so say that instead of retrying.

## Drafts

When the user wants to tell someone, write the draft in the conversation:
who it is for, the cause, the affected reports, the commitment's `ref`, and the
dashboard link. Then offer to adjust it. Only the user sends it.
