// Package desktophubs stores display metadata only. WebView2 owns logins.
package desktophubs

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"agenttether/internal/protocol"
)

type Hub struct {
	Origin string `json:"origin"`
	Name   string `json:"name,omitempty"`
	Role   string `json:"role,omitempty"`
}

type Directory struct {
	Home string `json:"home"`
	Last string `json:"last"`
	Hubs []Hub  `json:"hubs"`
}

func valid(value string) bool {
	origin, err := protocol.Origin(value)
	return err == nil && origin == value && len(value) <= 512
}

func label(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, text)
	return strings.Join(strings.Fields(text), " ")
}

func Load(home string, data []byte) Directory {
	var stored Directory
	if json.Unmarshal(data, &stored) != nil {
		// Build 141 saved an array of origins, with no last-selection marker.
		var old []string
		_ = json.Unmarshal(data, &old)
		stored = Directory{}
		for _, origin := range old {
			stored.Hubs = append(stored.Hubs, Hub{Origin: origin})
		}
	}
	d := Directory{Home: home, Hubs: []Hub{{Origin: home}}}
	for _, h := range stored.Hubs {
		d.merge(h)
	}
	if stored.Home == home && d.index(stored.Last) >= 0 {
		d.Last = stored.Last
	}
	return d
}

func (d Directory) index(origin string) int {
	return slices.IndexFunc(d.Hubs, func(h Hub) bool { return h.Origin == origin })
}

func (d *Directory) merge(h Hub) {
	if !valid(h.Origin) {
		return
	}
	h.Name, h.Role = label(h.Name), label(h.Role)
	i := d.index(h.Origin)
	if i < 0 {
		d.Hubs = append(d.Hubs, h)
		return
	}
	if h.Name == "" {
		h.Name = d.Hubs[i].Name
	}
	if h.Role == "" {
		h.Role = d.Hubs[i].Role
	}
	d.Hubs[i] = h
}

// A shared site can update only its own label. Only the management site
// can import bookmarks it already knows, never another site's credentials.
func (d *Directory) Visit(origin string, bookmarks []Hub) {
	if !valid(origin) {
		return
	}
	if d.index(origin) < 0 {
		d.merge(Hub{Origin: origin})
	}
	for _, h := range bookmarks {
		if h.Origin == origin {
			d.merge(h)
		} else if origin == d.Home && valid(h.Origin) {
			i := d.index(h.Origin)
			if i < 0 || d.Hubs[i].Name == "" || (h.Name != "" && h.Role == "") {
				// A stale management bookmark must not replace a login
				// reported by the site that owns the cookie.
				if i >= 0 && d.Hubs[i].Role != "" {
					h.Role = d.Hubs[i].Role
				}
				d.merge(h)
			}
		}
	}
	d.Last = origin
}

func (d Directory) Startup(fallback string) string {
	if d.Last != "" && d.Last != d.Home && d.index(d.Last) >= 0 {
		return d.Last
	}
	return fallback
}

// Older versions could remember a pair before they saved both bookmarks.
// Recover those addresses without changing the last selection or any label.
func (d *Directory) RememberRoutes(primary, standby string) {
	for _, origin := range []string{primary, standby} {
		if d.index(origin) < 0 {
			d.merge(Hub{Origin: origin})
		}
	}
}

// The two origins have separate WebView cookies. Pairing servers does not
// make an owner's login interchangeable with a shared member's login.
func (d Directory) SameAccount(primary, standby string) bool {
	a, b := d.index(primary), d.index(standby)
	return a >= 0 && b >= 0 && a != b && d.Hubs[a].Role != "" && d.Hubs[a].Role == d.Hubs[b].Role
}

// Choices only receives routes verified by the host on this launch. Keep
// both bookmarks when either account is unknown or the accounts differ.
func (d Directory) Choices(current, primary, standby, ready string) []Hub {
	if !d.SameAccount(primary, standby) {
		return d.Hubs
	}
	isRoute := func(origin string) bool { return origin == primary || origin == standby }
	preferred := primary
	if isRoute(current) {
		preferred = current
	} else if isRoute(ready) && d.index(ready) >= 0 {
		preferred = ready
	}
	chosen := d.index(preferred)
	if chosen < 0 {
		return d.Hubs
	}
	pair := d.Hubs[chosen]
	result := make([]Hub, 0, len(d.Hubs))
	inserted := false
	for _, h := range d.Hubs {
		if !isRoute(h.Origin) {
			result = append(result, h)
			continue
		}
		if !inserted {
			result = append(result, pair)
			inserted = true
		}
	}
	return result
}
