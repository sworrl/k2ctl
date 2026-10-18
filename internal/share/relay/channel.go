package relay

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sworrl/k2ctl/internal/share/wire"
)

// The `k2share channel` subcommands, as functions so main stays a flag parser and
// the tests can drive them.

// Pairing is what `channel new` prints once: the link for the printer and, for a
// private channel, the view key for the widget.
type Pairing struct {
	Channel Channel
	Link    string
	ViewKey string // empty for a public channel
}

// NewChannel mints a channel and its pairing link. feedHost is host:port of the
// feed listener as the printer will reach it.
func NewChannel(s *Store, name, feedHost string, private bool) (*Pairing, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("a channel needs a name")
	}
	if feedHost == "" || strings.Contains(feedHost, "/") {
		return nil, fmt.Errorf("feed host must be host:port, got %q", feedHost)
	}
	c, viewKey, err := s.Create(strings.TrimSpace(name), private)
	if err != nil {
		return nil, err
	}
	ch, _ := wire.ParseChannel(c.ID)
	key, _ := wire.ParseKey(c.Key)
	return &Pairing{Channel: *c, Link: wire.FormatLink(feedHost, ch, key), ViewKey: viewKey}, nil
}

// WidgetURL is the standalone page for a channel, with the view key in the
// fragment when there is one.
func WidgetURL(publicURL, id, viewKey string) string {
	u := strings.TrimRight(publicURL, "/") + "/widget/" + id
	if viewKey != "" {
		u += "#k=" + viewKey
	}
	return u
}

// EmbedSnippet is the two lines a site owner pastes.
func EmbedSnippet(publicURL, id, pubKey string) string {
	base := strings.TrimRight(publicURL, "/")
	pk := ` data-pubkey="` + pubKey + `"`
	if pubKey == "" {
		pk = ` data-pubkey="(shown by 'k2share channel list' after the printer's first hello)"`
	}
	return fmt.Sprintf("<div data-k2share=\"%s/c/%s\"%s style=\"width:100%%;aspect-ratio:16/9\"></div>\n<script src=\"%s/widget.js\" defer></script>\n", base, id, pk, base)
}

// PrintPairing writes the pairing to w the way the command does.
func PrintPairing(w io.Writer, p *Pairing, publicURL string) {
	fmt.Fprintf(w, "channel %s (%s)\n\n", p.Channel.ID, p.Channel.Name)
	fmt.Fprintf(w, "pairing link, paste it into k2ctl's Share page (it is shown once):\n\n  %s\n\n", p.Link)
	if p.ViewKey != "" {
		fmt.Fprintf(w, "private channel: the widget needs this view key (shown once):\n\n  %s\n\n", p.ViewKey)
	}
	if publicURL != "" {
		fmt.Fprintf(w, "widget page:   %s\n", WidgetURL(publicURL, p.Channel.ID, p.ViewKey))
		fmt.Fprintf(w, "embed:\n%s", EmbedSnippet(publicURL, p.Channel.ID, ""))
	}
}

// ListChannels prints a table of the channels: id, name, link state, pinned key.
func ListChannels(w io.Writer, s *Store, now time.Time) {
	tw := tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tLINK\tLAST SEEN\tJOB\tPRIVATE\tPRINTER KEY")
	for _, c := range s.List() {
		ch := s.get(c.ID)
		ch.mu.Lock()
		link := ch.link(now)
		ch.mu.Unlock()
		seen := "never"
		if !c.LastSeen.IsZero() {
			seen = now.Sub(c.LastSeen).Truncate(time.Second).String() + " ago"
		}
		pk := c.PubKey
		if pk == "" {
			pk = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%v\t%s\n", c.ID, c.Name, link, seen, c.Job, c.Private(), pk)
	}
	tw.Flush()
}
