package main

func schemaObj(props map[string]any, required []string) map[string]any {
	s := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func prop(typ, desc string) map[string]any {
	return map[string]any{"type": typ, "description": desc}
}

var toolSchemas = map[string]map[string]any{
	"obsidian_status": {
		"name":        "obsidian_status",
		"description": "Report sync and service status: devices online, pending items, conflicts, last sync (unknown when Syncthing is not configured), server time and timezone, and index status.",
		"inputSchema": schemaObj(map[string]any{}, nil),
	},
	"obsidian_list_notes": {
		"name":        "obsidian_list_notes",
		"description": "List notes and directories under a vault path.",
		"inputSchema": schemaObj(map[string]any{
			"path":      prop("string", "Vault-relative directory path (empty for vault root)."),
			"recursive": prop("boolean", "List recursively when true."),
			"limit":     map[string]any{"type": "integer", "description": "Maximum entries to return.", "minimum": 1, "maximum": 1000},
			"cursor":    prop("string", "Pagination cursor from a previous response."),
		}, nil),
	},
	"obsidian_read_note": {
		"name":        "obsidian_read_note",
		"description": "Read a note. Returns content, frontmatter, tags and SHA-256. Optional heading extracts a section. Attachments return metadata only.",
		"inputSchema": schemaObj(map[string]any{
			"path":    prop("string", "Vault-relative path."),
			"heading": prop("string", "Optional heading text or #-prefixed heading to extract."),
		}, []string{"path"}),
	},
	"obsidian_search": {
		"name":        "obsidian_search",
		"description": "Full-text and structured search with Chinese substring and case/fullwidth-insensitive English matching, tag filter, path prefix filter, and field:value frontmatter query syntax.",
		"inputSchema": schemaObj(map[string]any{
			"query":       prop("string", "Search query; field:value matches frontmatter."),
			"tag":         prop("string", "Filter by tag (with or without leading #)."),
			"path_prefix": prop("string", "Filter by vault-relative path prefix."),
			"limit":       map[string]any{"type": "integer", "description": "Page size.", "minimum": 1, "maximum": 200},
			"cursor":      prop("string", "Pagination cursor bound to index version and query."),
		}, nil),
	},
	"obsidian_recent": {
		"name":        "obsidian_recent",
		"description": "List recently modified files and attachments.",
		"inputSchema": schemaObj(map[string]any{
			"limit": map[string]any{"type": "integer", "description": "Maximum entries.", "minimum": 1, "maximum": 500},
		}, nil),
	},
	"obsidian_backlinks": {
		"name":        "obsidian_backlinks",
		"description": "List notes referencing the target note with paths and context lines.",
		"inputSchema": schemaObj(map[string]any{
			"path": prop("string", "Target note vault-relative path."),
		}, []string{"path"}),
	},
	"obsidian_tags": {
		"name":        "obsidian_tags",
		"description": "Return tag counts, optionally filtered by prefix.",
		"inputSchema": schemaObj(map[string]any{
			"prefix": prop("string", "Optional tag prefix filter."),
		}, nil),
	},
	"obsidian_create_note": {
		"name":        "obsidian_create_note",
		"description": "Create a new .md or .txt note atomically with optional idempotency_key.",
		"inputSchema": schemaObj(map[string]any{
			"path":            prop("string", "Vault-relative path ending in .md or .txt."),
			"content":         prop("string", "UTF-8 note content."),
			"idempotency_key": prop("string", "Optional idempotency key scoped to the calling agent."),
		}, []string{"path", "content"}),
	},
	"obsidian_append_note": {
		"name":        "obsidian_append_note",
		"description": "Append text to an existing note after verifying expected_sha256, with optional idempotency_key.",
		"inputSchema": schemaObj(map[string]any{
			"path":            prop("string", "Vault-relative path."),
			"content":         prop("string", "Text to append."),
			"expected_sha256": prop("string", "Current SHA-256 of the note."),
			"idempotency_key": prop("string", "Optional idempotency key scoped to the calling agent."),
		}, []string{"path", "content", "expected_sha256"}),
	},
	"obsidian_patch_note": {
		"name":        "obsidian_patch_note",
		"description": "Patch a note by heading, block id, or frontmatter field with append or replace.",
		"inputSchema": schemaObj(map[string]any{
			"path": prop("string", "Vault-relative path."),
			"target": map[string]any{
				"type":        "object",
				"description": "Heading (text + optional level), block (block_id), or frontmatter (field).",
				"properties": map[string]any{
					"type":     map[string]any{"type": "string", "enum": []string{"heading", "block", "frontmatter"}},
					"text":     prop("string", "Heading text."),
					"level":    map[string]any{"type": "integer", "minimum": 1, "maximum": 6},
					"block_id": prop("string", "Block id without ^."),
					"field":    prop("string", "Frontmatter field name."),
				},
				"required":             []string{"type"},
				"additionalProperties": true,
			},
			"operation":       map[string]any{"type": "string", "enum": []string{"append", "replace"}},
			"content":         prop("string", "Content to append or replace with."),
			"expected_sha256": prop("string", "Current SHA-256 of the note."),
		}, []string{"path", "target", "operation", "content", "expected_sha256"}),
	},
	"obsidian_replace_text": {
		"name":        "obsidian_replace_text",
		"description": "Replace exact text occurrences in a note after verifying expected_sha256.",
		"inputSchema": schemaObj(map[string]any{
			"path":            prop("string", "Vault-relative path."),
			"old_text":        prop("string", "Exact text to find."),
			"new_text":        prop("string", "Replacement text."),
			"expected_sha256": prop("string", "Current SHA-256 of the note."),
		}, []string{"path", "old_text", "new_text", "expected_sha256"}),
	},
	"obsidian_move_note": {
		"name":        "obsidian_move_note",
		"description": "Move or rename a note and update wikilinks, embeds, aliases and Markdown links atomically.",
		"inputSchema": schemaObj(map[string]any{
			"from":            prop("string", "Source vault-relative path."),
			"to":              prop("string", "Destination vault-relative path."),
			"expected_sha256": prop("string", "Current SHA-256 of the source note."),
		}, []string{"from", "to", "expected_sha256"}),
	},
	"obsidian_delete_note": {
		"name":        "obsidian_delete_note",
		"description": "Move a note to vault/.trash preserving relative structure. Requires delete scope, confirm=true and expected_sha256.",
		"inputSchema": schemaObj(map[string]any{
			"path":            prop("string", "Vault-relative path."),
			"expected_sha256": prop("string", "Current SHA-256 of the note."),
			"confirm":         map[string]any{"type": "boolean", "description": "Must be true to confirm deletion."},
		}, []string{"path", "expected_sha256", "confirm"}),
	},
	"obsidian_list_conflicts": {
		"name":        "obsidian_list_conflicts",
		"description": "List Syncthing conflict copy files and their original paths.",
		"inputSchema": schemaObj(map[string]any{}, nil),
	},
	"obsidian_validate_note": {
		"name":        "obsidian_validate_note",
		"description": "Read-only validation of a note by path or raw content: frontmatter, fences, Mermaid diagram types, Tasks dates, unresolved wikilinks, size/BOM/newlines.",
		"inputSchema": schemaObj(map[string]any{
			"path":    prop("string", "Vault-relative path to validate."),
			"content": prop("string", "Raw Markdown content to validate."),
		}, nil),
	},
}

func toolList() []map[string]any {
	order := []string{
		"obsidian_status", "obsidian_list_notes", "obsidian_read_note", "obsidian_search",
		"obsidian_recent", "obsidian_backlinks", "obsidian_tags", "obsidian_create_note",
		"obsidian_append_note", "obsidian_patch_note", "obsidian_replace_text",
		"obsidian_move_note", "obsidian_delete_note", "obsidian_list_conflicts",
		"obsidian_validate_note",
	}
	out := make([]map[string]any, 0, len(order))
	for _, n := range order {
		out = append(out, toolSchemas[n])
	}
	return out
}
