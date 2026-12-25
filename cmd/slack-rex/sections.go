package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/termtext"
)

const sectionsUsage = `usage: slack-rex sections --team TEAM_ID ACTION
  list
  create NAME [EMOJI]
  rename SECTION_ID NAME
  emoji SECTION_ID EMOJI (use "" to clear)
  sort SECTION_ID alphabetical|recent|priority
  filter SECTION_ID all|active|unread|mentions
  reorder SECTION_ID... (complete order)
  move SECTION_ID|default CONVERSATION_ID...
  delete SECTION_ID --confirm-count N (use list to check membership)`

func runSections(call func(context.Context, string, any, any) error, out io.Writer, args []string) error {
	fs := flag.NewFlagSet("sections", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	team := fs.String("team", "", "Workspace ID")
	confirm := fs.String("confirm-count", "", "Expected number of conversations when deleting a section")
	args, err := parseArgs(fs, args, noText)
	if err == flag.ErrHelp {
		_, err = fmt.Fprintln(out, sectionsUsage)
		return err
	} else if err != nil {
		return err
	}
	if *confirm != "" && (len(args) == 0 || args[0] != "delete") {
		return errors.New("--confirm-count is only valid for delete")
	}
	if strings.TrimSpace(*team) == "" || len(args) == 0 {
		return errors.New(sectionsUsage)
	}
	var layout rpc.SectionLayout
	if args[0] == "list" && len(args) == 1 {
		var layouts map[string]rpc.SectionLayout
		if err := call(context.Background(), "sections", rpc.SectionsParams{TeamID: *team}, &layouts); err != nil {
			return err
		}
		var ok bool
		if layout, ok = layouts[*team]; !ok {
			return errors.New("no layout available, check the workspace ID and section support")
		}
	} else {
		p := rpc.SectionEditParams{TeamID: *team, Action: args[0]}
		for i, v := range args[1:] {
			if p.Action == "emoji" && i == 1 && v == "" {
				continue
			}
			if strings.TrimSpace(v) == "" {
				return errors.New(sectionsUsage)
			}
		}
		switch {
		case p.Action == "sort" && len(args) == 3:
			p.Action = "preferences"
			p.SectionID = args[1]
			switch args[2] {
			case "alphabetical", "recent", "priority":
				p.Sort = args[2]
			default:
				return errors.New("unsupported section sort\n" + sectionsUsage)
			}
		case p.Action == "filter" && len(args) == 3:
			p.Action = "preferences"
			p.SectionID = args[1]
			switch args[2] {
			case "all", "active", "unread", "mentions":
				p.Filter = args[2]
			default:
				return errors.New("unsupported section filter\n" + sectionsUsage)
			}
		case p.Action == "create" && (len(args) == 2 || len(args) == 3):
			p.Name = args[1]
			if len(args) == 3 {
				p.Emoji = &args[2]
			}
		case (p.Action == "rename" || p.Action == "emoji") && len(args) == 3:
			p.Action = "update"
			p.SectionID = args[1]
			if args[0] == "rename" {
				p.Name = args[2]
			} else {
				p.Emoji = &args[2]
			}
		case p.Action == "delete" && len(args) == 2:
			n, err := strconv.Atoi(*confirm)
			if err != nil || n < 0 {
				return errors.New(sectionsUsage)
			}
			p.SectionID = args[1]
			p.ConfirmCount = &n
		case p.Action == "reorder" && len(args) >= 2:
			p.Order = args[1:]
		case p.Action == "move" && len(args) >= 3:
			if args[1] != "default" {
				p.SectionID = args[1]
			}
			p.ChannelIDs = args[2:]
		default:
			return errors.New(sectionsUsage)
		}
		if err := call(context.Background(), "section_edit", p, &layout); err != nil {
			return fmt.Errorf("%w. Check the latest layout in Slack before retrying", err)
		}
	}
	var b strings.Builder
	if !layout.Editable {
		b.WriteString("cached layout (read-only)\n")
	}
	for _, s := range layout.Sections {
		fmt.Fprintf(&b, "%s\t%s\t%q %q\tsort=%q filter=%q\t%d conversations: %s\n", s.ID, s.Type,
			termtext.Sanitize(s.Name), termtext.Sanitize(s.Emoji),
			termtext.Sanitize(s.Sort), termtext.Sanitize(s.Filter),
			len(s.ChannelIDs), strings.Join(s.ChannelIDs, " "))
	}
	_, err = io.WriteString(out, termtext.Sanitize(b.String()))
	return err
}
