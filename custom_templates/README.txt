Custom templates (local runs)
=============================

For running the server yourself (stdio or http without Docker), drop your own
prompt templates (.md files) here and pass --custom-templates ./custom_templates
(or GO_MCP_TEMPLATE_CUSTOM_TEMPLATES). They are picked up within 30 seconds, and
one named like a built-in template replaces it.

In Docker the server keeps its custom templates in its own volume instead,
and the gateway creates, edits and deletes them over mutual TLS. Nothing here
is mounted into the container.

Only .md files are loaded, so this note is not served as a prompt. Everything
here except this note is git-ignored and kept out of the image.
