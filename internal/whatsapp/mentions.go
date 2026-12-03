package whatsapp

import (
	"cmp"
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var (
	numberMention = regexp.MustCompile(`(^|[^\p{L}\p{N}_.@])@(\d{6,16})\b`)
	nameMention   = regexp.MustCompile(`(^|[^\p{L}\p{N}_.@])@(\p{L}[\p{L}\p{N}_]*)`)
)

// Mentions makes each @<number> in a group text a real mention, of a member's @lid id where the group
// lists them by one (the text then carries that id's digits, as WhatsApp's own mentions do).
func (g Group) Mentions(text string) (string, []string) {
	var ids []string
	text = numberMention.ReplaceAllStringFunc(text, func(m string) string {
		sub := numberMention.FindStringSubmatch(m)
		digits := sub[2]
		id := digits + "@c.us"
		if i := slices.IndexFunc(g.Members, func(m Member) bool {
			return m.Number == digits || strings.TrimSuffix(m.ID, "@lid") == digits
		}); i >= 0 {
			id = g.Members[i].ID
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
		user, _, _ := strings.Cut(id, "@")
		return sub[1] + "@" + user
	})
	return text, ids
}

// NameMentions writes each @Name in a group text as the @<number> (or @lid digits) of the one member it names: by their guest name,
// the name the account saved them under, or their WhatsApp name, whole or its first word, in any case and with
// or without Turkish letters. A name that fits nobody or several members is left as it is.
func (c *Client) NameMentions(ctx context.Context, g Group, text string) string {
	if !nameMention.MatchString(text) {
		return text
	}
	guests := c.Guests.List()
	names := map[string][]string{}
	for _, m := range g.Members {
		num := m.Number
		if num == "" && strings.HasSuffix(m.ID, "@lid") {
			num, _ = c.Phone(ctx, m.ID)
		}
		user, _, _ := strings.Cut(m.ID, "@")
		tag := cmp.Or(m.Number, user)
		said := []string{m.Name}
		if num != "" {
			for name, n := range guests {
				if n == num {
					said = append(said, name)
				}
			}
			saved, push := c.contactNames(ctx, num+"@c.us")
			said = append(said, saved, push)
		}
		for _, n := range said {
			if first, _, _ := strings.Cut(strings.TrimSpace(n), " "); first != "" {
				for _, k := range []string{fold(n), fold(first)} {
					if !slices.Contains(names[k], tag) {
						names[k] = append(names[k], tag)
					}
				}
			}
		}
	}
	return nameMention.ReplaceAllStringFunc(text, func(m string) string {
		sub := nameMention.FindStringSubmatch(m)
		if nums := names[fold(sub[2])]; len(nums) == 1 {
			return sub[1] + "@" + nums[0]
		}
		return m
	})
}

var turkish = strings.NewReplacer("ı", "i", "ç", "c", "ğ", "g", "ş", "s", "ö", "o", "ü", "u")

func fold(s string) string {
	return turkish.Replace(strings.ToLower(strings.NewReplacer("İ", "i", "I", "i").Replace(strings.TrimSpace(s))))
}

func (c *Client) contactNames(ctx context.Context, id string) (saved, push string) {
	var out struct{ Name, PushName string }
	c.do(ctx, "GET", "/contacts/"+url.PathEscape(id), nil, &out)
	return out.Name, out.PushName
}
