package tui

import "strings"

// emoticon is a text smiley offered by the picker (see picker.go). text is
// printable ASCII only (Windows consoles), name and keys are lowercase
// letters only: typing anything else after ':' closes the picker, so typing
// ":-)", ":)", ":D" or ":P" by hand is never in the way. No name or key
// starts with 'p', 'o' or 'x', so ":p", ":o" and ":x" are left alone too.
type emoticon struct {
	text string
	name string
	keys []string
}

var emoticons = []emoticon{
	{":-)", "smile", []string{"happy"}},
	{":)", "smiley", nil},
	{";-)", "wink", nil},
	{":-D", "grin", []string{"big", "happy"}},
	{"XD", "laugh", []string{"lol", "rofl"}},
	{":-P", "tongue", []string{"silly", "cheeky"}},
	{":-(", "sad", []string{"unhappy", "frown"}},
	{":'(", "cry", []string{"tears", "sad"}},
	{":-O", "surprised", []string{"wow", "shock"}},
	{":-/", "confused", []string{"meh", "skeptical"}},
	{":-|", "neutral", []string{"meh", "blank"}},
	{">:(", "angry", []string{"mad", "grr"}},
	{">:-)", "evil", []string{"devil", "grin"}},
	{"O:-)", "angel", []string{"innocent", "halo"}},
	{"<3", "heart", []string{"love"}},
	{"</3", "broken", []string{"heartbreak"}},
	{"@}->--", "rose", []string{"flower", "love"}},
	{"8-)", "cool", []string{"glasses"}},
	{"B-)", "shades", []string{"cool", "sunglasses"}},
	{"o_O", "huh", []string{"what", "weird"}},
	{"O_o", "weird", []string{"huh", "what"}},
	{"^_^", "joy", []string{"happy", "cute"}},
	{"^^", "cute", []string{"happy"}},
	{"^_^;", "sweat", []string{"nervous", "awkward"}},
	{"-_-", "annoyed", []string{"unamused", "meh"}},
	{"T_T", "sob", []string{"tears", "cry"}},
	{">_<", "ugh", []string{"frustrated", "argh"}},
	{"x_x", "dead", []string{"tired", "ko"}},
	{"$_$", "money", []string{"rich", "cash"}},
	{":-*", "kiss", []string{"love"}},
	{":-$", "blush", []string{"embarrassed"}},
	{":-X", "mute", []string{"secret", "zip"}},
	{":-&", "sick", []string{"ill", "nausea"}},
	{"\\o/", "cheer", []string{"hooray", "yay", "win"}},
	{"o/", "wave", []string{"hi", "hello"}},
	{"\\o", "bye", []string{"wave"}},
	{"\\_(o_o)_/", "shrug", []string{"dunno", "whatever"}},
	{"(>_<)> ___", "tableflip", []string{"flip", "rage"}},
	{"___ <(^_^<)", "unflip", []string{"calm", "table"}},
	{"(/_-)", "facepalm", []string{"doh", "sigh"}},
	{"( o_~)", "lenny", []string{"smug", "sly"}},
	{"m(_ _)m", "bow", []string{"sorry", "thanks"}},
	{"(>^_^)>", "hug", []string{"hugs"}},
	{"\\(^_^)/", "dance", []string{"boogie", "yay"}},
	{"(-_-)zzz", "sleepy", []string{"sleep", "bored"}},
	{"=^.^=", "cat", []string{"kitty", "meow"}},
	{"<><", "fish", nil},
	{"c[_]", "coffee", []string{"tea", "cup"}},
}

// emoMatches returns the emoticons whose name, then whose keywords, start
// with q (q is lowercase letters); each at most once, in list order within
// each group. An empty q matches all.
func emoMatches(q string) []emoticon {
	var byName, byKey []emoticon
	for _, e := range emoticons {
		switch {
		case strings.HasPrefix(e.name, q):
			byName = append(byName, e)
		case anyPrefix(e.keys, q):
			byKey = append(byKey, e)
		}
	}
	return append(byName, byKey...)
}

func anyPrefix(ss []string, p string) bool {
	for _, s := range ss {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// emoQueryRune reports whether r may follow ':' in a picker query.
func emoQueryRune(r rune) bool { return r >= 'a' && r <= 'z' }
