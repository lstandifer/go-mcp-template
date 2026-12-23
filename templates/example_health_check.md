---
name: example_health_check
title: Target health check
description: A routine health check across the configured targets, summarizing status and highlighting any unhealthy targets.
arguments:
  - name: targets
    description: Comma-separated target names to check. Leave empty for every target.
    required: false
    default: every target
  - name: output
    description: Report format when exporting (markdown or csv).
    required: false
    default: markdown
---

# Target health check

Check these targets: **{{targets}}** (when it says every target, omit `targets`
from every tool call). Every tool used here is read-only.

## Steps

1. Call `list_targets` to verify which targets are configured and note their
   region and group.
2. Call `get_target_status` for the selected targets.
3. If the user asked for a downloadable file, call `export_report` with
   `output` set to `{{output}}`.

## Report

Summarize the results in a table:

| Target | Region | Group | Version | Healthy | Details |
|---|---|---|---|---|---|

List any unhealthy or unreachable targets first under **Attention**, followed by
recommended next steps.
