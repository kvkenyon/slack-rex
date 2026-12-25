package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
	"github.com/kvkenyon/slack-rex/internal/termtext"
	"github.com/kvkenyon/slack-rex/internal/version"
)

// Caller invokes RPC methods on the local slack-rex daemon.
type Caller interface {
	Call(ctx context.Context, method string, params any, result any) error
}

// Options configures the stdio MCP server.
type Options = config.AgentPermissions

// Server implements the Model Context Protocol (MCP) over stdio JSON-RPC 2.0.
type Server struct {
	caller Caller
	opts   Options
}

// NewServer constructs an MCP server backed by the local slack-rex daemon.
func NewServer(caller Caller, opts Options) *Server {
	return &Server{caller: caller, opts: opts}
}

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type resourceDef struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MimeType    string `json:"mimeType"`
}

// ServeStdio reads newline-delimited JSON-RPC 2.0 requests from r and writes responses to w.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req jsonRPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &jsonRPCError{Code: -32700, Message: "parse error: " + termtext.Sanitize(err.Error())},
			})
			continue
		}
		resp := s.handleRequest(ctx, req)
		if resp == nil {
			continue // notification — no response expected
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) handleRequest(ctx context.Context, req jsonRPCRequest) *jsonRPCResponse {
	// Notifications have no ID (or explicit JSON null) and must not receive a response.
	hasNoID := len(req.ID) == 0 || string(req.ID) == "null"
	isNotification := hasNoID && strings.HasPrefix(req.Method, "notifications/")
	if isNotification {
		return nil
	}

	okResp := func(res any) *jsonRPCResponse {
		if len(req.ID) == 0 {
			return nil
		}
		return &jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: res}
	}
	errResp := func(code int, msg string) *jsonRPCResponse {
		if len(req.ID) == 0 {
			return nil
		}
		return &jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &jsonRPCError{Code: code, Message: termtext.Sanitize(msg)}}
	}

	switch req.Method {
	case "initialize":
		protoVer := "2024-11-05"
		var initParams struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err := json.Unmarshal(req.Params, &initParams); err == nil && initParams.ProtocolVersion != "" {
			protoVer = initParams.ProtocolVersion
		}
		return okResp(map[string]any{
			"protocolVersion": protoVer,
			"capabilities": map[string]any{
				"tools":     map[string]any{},
				"resources": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    "slack-rex",
				"version": version.Version,
			},
			"instructions": "slack-rex provides fast, local SQLite + Hybrid/Semantic Slack access without Slack OAuth apps. Prefer slack_stage_draft over sending directly so the human reviews and presses Enter inside the TUI.",
		})

	case "ping":
		return okResp(map[string]any{})

	case "tools/list":
		return okResp(map[string]any{"tools": s.tools()})

	case "tools/call":
		var callParams struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &callParams); err != nil {
			return errResp(-32602, "invalid params: "+err.Error())
		}
		out, isErr := s.callTool(ctx, callParams.Name, callParams.Arguments)
		return okResp(map[string]any{
			"content": []map[string]string{
				{"type": "text", "text": termtext.Sanitize(out)},
			},
			"isError": isErr,
		})

	case "resources/list":
		return okResp(map[string]any{
			"resources": []resourceDef{
				{
					URI:         "slack://inbox",
					Name:        "Slack Unread Inbox",
					Description: "Prioritized unread mentions, DMs, threads, drafts, and channels",
					MimeType:    "application/json",
				},
				{
					URI:         "slack://drafts",
					Name:        "Staged Slack Drafts",
					Description: "Draft replies staged for human review in slack-rex",
					MimeType:    "application/json",
				},
			},
		})

	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp(-32602, "invalid params: "+err.Error())
		}
		var data any
		var err error
		switch p.URI {
		case "slack://inbox":
			var items []store.InboxItem
			err = s.caller.Call(ctx, "inbox", rpc.InboxParams{}, &items)
			data = items
		case "slack://drafts":
			var drafts []store.Draft
			err = s.caller.Call(ctx, "draft_list", rpc.ChannelsParams{}, &drafts)
			data = drafts
		default:
			return errResp(-32602, "unknown resource URI: "+p.URI)
		}
		if err != nil {
			return errResp(-32000, err.Error())
		}
		b, _ := json.MarshalIndent(data, "", "  ")
		return okResp(map[string]any{
			"contents": []map[string]string{
				{"uri": p.URI, "mimeType": "application/json", "text": termtext.Sanitize(string(b))},
			},
		})

	default:
		if len(req.ID) == 0 {
			return nil
		}
		return errResp(-32601, "method not found: "+req.Method)
	}
}

func (s *Server) tools() []toolDef {
	defs := []toolDef{
		{
			Name:        "slack_sections",
			Description: "List sidebar sections and conversation IDs by workspace. Offline layouts are cached. Editable indicates workspace availability, not agent permissions.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{
				"team_id": map[string]any{"type": "string", "description": "Optional workspace team ID"},
			}},
		},
		{
			Name:        "slack_status",
			Description: "Show slack-rex daemon status, connected workspaces, unread/mention counts, and version.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "slack_inbox",
			Description: "List prioritized unread Slack mentions, DMs, unread threads, staged drafts, and unread channels.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"team_id":       map[string]any{"type": "string", "description": "Optional workspace team ID"},
					"include_muted": map[string]any{"type": "boolean", "description": "Include muted channels"},
				},
			},
		},
		{
			Name:        "slack_digest",
			Description: "Export unread conversations with recent message history for summarization or morning catch-up briefings.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"team_id":              map[string]any{"type": "string", "description": "Optional workspace team ID"},
					"messages_per_channel": map[string]any{"type": "integer", "description": "Recent messages per unread channel (default 10)"},
				},
			},
		},
		{
			Name:        "slack_channels",
			Description: "List cached Slack channels and DMs (optionally filtered by substring query).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"team_id": map[string]any{"type": "string"},
					"query":   map[string]any{"type": "string", "description": "Optional case-insensitive name filter"},
				},
			},
		},
		{
			Name:        "slack_read",
			Description: "Read messages in a Slack channel, DM, or specific thread. Accepts channel ID or name (e.g. #engineering or @Alice).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"channel":   map[string]any{"type": "string", "description": "Channel ID or display name (e.g. #engineering, @Alice, C123)"},
					"team_id":   map[string]any{"type": "string"},
					"thread_ts": map[string]any{"type": "string", "description": "Optional parent message ts to read all replies in that thread"},
					"limit":     map[string]any{"type": "integer", "description": "Max messages to return (default 30)"},
					"refresh":   map[string]any{"type": "boolean", "description": "Fetch latest from Slack API instead of cache only"},
				},
				"required": []string{"channel"},
			},
		},
		{
			Name:        "slack_search",
			Description: "Search Slack messages using hybrid (FTS5 + semantic vectors), local FTS5, semantic, or Slack remote search. Supports inline filters: in:#channel, from:@user, is:thread, has:file, has:link.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":   map[string]any{"type": "string", "description": "Search query (supports in:#chan, from:@user, is:thread, has:file, has:link)"},
					"mode":    map[string]any{"type": "string", "enum": []string{"hybrid", "local", "semantic", "remote"}, "description": "Search mode (default: hybrid)"},
					"team_id": map[string]any{"type": "string"},
					"limit":   map[string]any{"type": "integer", "description": "Max hits to return (default 20)"},
				},
				"required": []string{"query"},
			},
		},
		{
			Name:        "slack_stage_draft",
			Description: "Stage a draft reply for human review in slack-rex TUI (SAFE: does NOT send to Slack). The user sees an Agent draft banner in their composer and presses Enter to send.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"channel":   map[string]any{"type": "string", "description": "Target channel ID or display name (e.g. #engineering or @Alice)"},
					"text":      map[string]any{"type": "string", "description": "Draft message text (Slack mrkdwn supported)"},
					"thread_ts": map[string]any{"type": "string", "description": "Optional parent ts to draft a thread reply"},
					"team_id":   map[string]any{"type": "string"},
				},
				"required": []string{"channel", "text"},
			},
		},
		{
			Name:        "slack_list_drafts",
			Description: "List all staged drafts waiting for human review in slack-rex.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"team_id": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "slack_mark_read",
			Description: "Mark a Slack channel, DM, or subscribed thread as read.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"channel":   map[string]any{"type": "string"},
					"thread_ts": map[string]any{"type": "string", "description": "Optional thread_ts to mark just that thread read"},
					"team_id":   map[string]any{"type": "string"},
				},
				"required": []string{"channel"},
			},
		},
	}

	if s.opts.AllowSectionEdits {
		defs = append(defs, toolDef{
			Name:        "slack_section_edit",
			Description: "Edit one online workspace. Use slack_sections first. Create requires name. Update a custom section by ID with name or emoji. Delete only after explicit confirmation of the current conversation count. Use preferences with a custom section ID and sort, filter or both. Omitted preferences stay unchanged.",
			InputSchema: map[string]any{
				"type": "object", "additionalProperties": false, "required": []string{"team_id", "action"},
				"properties": map[string]any{
					"team_id":       map[string]any{"type": "string"},
					"action":        map[string]any{"type": "string", "enum": []string{"create", "update", "preferences", "move", "reorder", "delete"}},
					"section_id":    map[string]any{"type": "string", "description": "Target ID. For move, an empty string returns conversations to their default home."},
					"name":          map[string]any{"type": "string"},
					"emoji":         map[string]any{"type": "string", "description": "Emoji name without colons. Use an empty string to clear it on update."},
					"channel_ids":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "One or more conversation IDs for move"},
					"order":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Complete sequence of section IDs for reorder"},
					"sort":          map[string]any{"type": "string", "enum": []string{"alphabetical", "recent", "priority"}},
					"filter":        map[string]any{"type": "string", "enum": []string{"all", "active", "unread", "mentions"}},
					"confirm_count": map[string]any{"type": "integer", "minimum": 0, "description": "Required for delete, including zero"},
				},
			},
		})
	}
	if s.opts.AllowSend {
		defs = append(defs,
			toolDef{
				Name:        "slack_react",
				Description: "Add or remove an emoji reaction on a Slack message (enabled because --allow-send was passed).",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"channel": map[string]any{"type": "string"},
						"ts":      map[string]any{"type": "string", "description": "Message timestamp"},
						"emoji":   map[string]any{"type": "string", "description": "Emoji shortcode without colons (e.g. thumbsup, eyes, white_check_mark)"},
						"remove":  map[string]any{"type": "boolean"},
						"team_id": map[string]any{"type": "string"},
					},
					"required": []string{"channel", "ts", "emoji"},
				},
			},
			toolDef{
				Name:        "slack_send",
				Description: "Send a Slack message or thread reply immediately (enabled because --allow-send was passed). Prefer slack_stage_draft unless the user explicitly asked to send.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"channel":   map[string]any{"type": "string"},
						"text":      map[string]any{"type": "string"},
						"thread_ts": map[string]any{"type": "string"},
						"broadcast": map[string]any{"type": "boolean"},
						"team_id":   map[string]any{"type": "string"},
					},
					"required": []string{"channel", "text"},
				},
			},
		)
	}
	return defs
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) (string, bool) {
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage("{}")
	}
	marshal := func(v any, err error) (string, bool) {
		if err != nil {
			return "error: " + err.Error(), true
		}
		b, merr := json.MarshalIndent(v, "", "  ")
		if merr != nil {
			return "error: " + merr.Error(), true
		}
		return string(b), false
	}

	switch name {
	case "slack_sections":
		var p rpc.SectionsParams
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return marshal(nil, err)
		}
		var layouts map[string]rpc.SectionLayout
		err := s.caller.Call(ctx, "sections", p, &layouts)
		return marshal(layouts, err)

	case "slack_section_edit":
		if !s.opts.AllowSectionEdits {
			return "error: slack_section_edit requires --allow-section-edits", true
		}
		var args struct {
			rpc.SectionEditParams
			Target *string `json:"section_id"`
		}
		dec := json.NewDecoder(bytes.NewReader(rawArgs))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&args); err != nil {
			return marshal(nil, err)
		}
		p := args.SectionEditParams
		if args.Target != nil {
			p.SectionID = *args.Target
		}
		hasPreferences := p.Sort != "" || p.Filter != ""
		if p.Action != "preferences" && hasPreferences {
			return "error: sort and filter require the preferences action", true
		}
		switch p.Action {
		case "preferences":
			if p.SectionID == "" || !hasPreferences {
				return "error: preferences requires section_id and at least one of sort or filter", true
			}
		case "move":
			if args.Target == nil {
				return "error: specify section_id (empty string for default home)", true
			}
		case "delete":
			if p.ConfirmCount == nil {
				return "error: confirm_count is required for deletion", true
			}
		case "create", "update", "reorder":
		default:
			return "error: unsupported section action", true
		}
		var layout rpc.SectionLayout
		err := s.caller.Call(ctx, "section_edit", p, &layout)
		return marshal(layout, err)

	case "slack_status":
		var res rpc.StatusResult
		return marshal(res, s.caller.Call(ctx, "status", nil, &res))

	case "slack_inbox":
		var p rpc.InboxParams
		_ = json.Unmarshal(rawArgs, &p)
		var res []store.InboxItem
		return marshal(res, s.caller.Call(ctx, "inbox", p, &res))

	case "slack_digest":
		var args struct {
			TeamID             string `json:"team_id"`
			MessagesPerChannel int    `json:"messages_per_channel"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		if args.MessagesPerChannel <= 0 {
			args.MessagesPerChannel = 10
		}
		var items []store.InboxItem
		if err := s.caller.Call(ctx, "inbox", rpc.InboxParams{TeamID: args.TeamID}, &items); err != nil {
			return "error: " + err.Error(), true
		}
		type digestEntry struct {
			Inbox    store.InboxItem `json:"inbox"`
			Messages []store.Message `json:"messages"`
		}
		out := make([]digestEntry, 0, len(items))
		for _, it := range items {
			var msgs []store.Message
			if it.Kind == "thread" && it.ThreadTS != "" {
				var tr rpc.MessagesResult
				if err := s.caller.Call(ctx, "thread", rpc.ThreadParams{
					TeamID:   it.TeamID,
					Channel:  it.ChannelID,
					ThreadTS: it.ThreadTS,
				}, &tr); err == nil {
					msgs = tr.Messages
				}
			} else {
				var res rpc.MessagesResult
				if err := s.caller.Call(ctx, "messages", rpc.MessagesParams{
					TeamID:  it.TeamID,
					Channel: it.ChannelID,
					Limit:   args.MessagesPerChannel,
				}, &res); err == nil {
					msgs = res.Messages
				}
			}
			out = append(out, digestEntry{Inbox: it, Messages: msgs})
		}
		return marshal(out, nil)

	case "slack_channels":
		var args struct {
			TeamID string `json:"team_id"`
			Query  string `json:"query"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		var chans []store.Channel
		if err := s.caller.Call(ctx, "channels", rpc.ChannelsParams{TeamID: args.TeamID}, &chans); err != nil {
			return "error: " + err.Error(), true
		}
		q := strings.ToLower(strings.TrimSpace(args.Query))
		if q != "" {
			filtered := chans[:0]
			for _, c := range chans {
				if strings.Contains(strings.ToLower(c.DisplayName), q) || strings.Contains(strings.ToLower(c.Name), q) || strings.Contains(strings.ToLower(c.Topic), q) {
					filtered = append(filtered, c)
				}
			}
			chans = filtered
		}
		return marshal(chans, nil)

	case "slack_read":
		var args struct {
			TeamID   string `json:"team_id"`
			Channel  string `json:"channel"`
			ThreadTS string `json:"thread_ts"`
			Limit    int    `json:"limit"`
			Refresh  bool   `json:"refresh"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Channel) == "" {
			return "error: channel is required", true
		}
		if args.ThreadTS != "" {
			var res rpc.MessagesResult
			err := s.caller.Call(ctx, "thread", rpc.ThreadParams{
				TeamID:   args.TeamID,
				Channel:  args.Channel,
				ThreadTS: args.ThreadTS,
				Refresh:  args.Refresh,
			}, &res)
			return marshal(res, err)
		}
		if args.Limit <= 0 {
			args.Limit = 30
		}
		var res rpc.MessagesResult
		err := s.caller.Call(ctx, "messages", rpc.MessagesParams{
			TeamID:  args.TeamID,
			Channel: args.Channel,
			Limit:   args.Limit,
			Refresh: args.Refresh,
		}, &res)
		return marshal(res, err)

	case "slack_search":
		var args struct {
			TeamID string `json:"team_id"`
			Query  string `json:"query"`
			Mode   string `json:"mode"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Query) == "" {
			return "error: query is required", true
		}
		if args.Mode == "" {
			args.Mode = "hybrid"
		}
		if args.Limit <= 0 {
			args.Limit = 20
		}
		var res rpc.SearchResult
		err := s.caller.Call(ctx, "search_v2", rpc.SearchParams{
			TeamID: args.TeamID,
			Query:  args.Query,
			Mode:   args.Mode,
			Limit:  args.Limit,
			Remote: args.Mode == "remote",
		}, &res)
		return marshal(res, err)

	case "slack_stage_draft":
		var args struct {
			TeamID   string `json:"team_id"`
			Channel  string `json:"channel"`
			ThreadTS string `json:"thread_ts"`
			Text     string `json:"text"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Channel) == "" || strings.TrimSpace(args.Text) == "" {
			return "error: channel and text are required", true
		}
		var draft store.Draft
		err := s.caller.Call(ctx, "draft_set", rpc.DraftSetParams{
			TeamID:   args.TeamID,
			Channel:  args.Channel,
			ThreadTS: args.ThreadTS,
			Text:     args.Text,
			Source:   "agent",
		}, &draft)
		return marshal(map[string]any{
			"staged": true,
			"note":   "Draft staged for human review in slack-rex TUI (not sent to Slack).",
			"draft":  draft,
		}, err)

	case "slack_list_drafts":
		var p rpc.ChannelsParams
		_ = json.Unmarshal(rawArgs, &p)
		var drafts []store.Draft
		return marshal(drafts, s.caller.Call(ctx, "draft_list", p, &drafts))

	case "slack_mark_read":
		var args struct {
			TeamID   string `json:"team_id"`
			Channel  string `json:"channel"`
			ThreadTS string `json:"thread_ts"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Channel) == "" {
			return "error: channel is required", true
		}
		if args.ThreadTS != "" {
			var res map[string]any
			err := s.caller.Call(ctx, "mark_thread_read", rpc.MarkThreadReadParams{
				TeamID:   args.TeamID,
				Channel:  args.Channel,
				ThreadTS: args.ThreadTS,
			}, &res)
			return marshal(res, err)
		}
		var res map[string]any
		err := s.caller.Call(ctx, "mark_read", rpc.MarkReadParams{
			TeamID:    args.TeamID,
			Channel:   args.Channel,
			Immediate: true,
		}, &res)
		return marshal(res, err)

	case "slack_react":
		if !s.opts.AllowSend {
			return "error: slack_react is disabled by default for safety. Start the MCP server with `slack-rex mcp --allow-send` to allow reactions.", true
		}
		var args rpc.ReactParams
		if err := json.Unmarshal(rawArgs, &args); err != nil || args.Channel == "" || args.TS == "" || args.Emoji == "" {
			return "error: channel, ts, and emoji are required", true
		}
		var res map[string]any
		return marshal(res, s.caller.Call(ctx, "react", args, &res))

	case "slack_send":
		if !s.opts.AllowSend {
			return "error: slack_send is disabled by default for safety. Use slack_stage_draft to stage a draft for human review, or start the MCP server with `slack-rex mcp --allow-send`.", true
		}
		var args rpc.SendParams
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Channel) == "" || strings.TrimSpace(args.Text) == "" {
			return "error: channel and text are required", true
		}
		var msg store.Message
		return marshal(msg, s.caller.Call(ctx, "send", args, &msg))

	default:
		return fmt.Sprintf("error: unknown tool %q", name), true
	}
}
