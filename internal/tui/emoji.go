package tui

import (
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/kvkenyon/slack-rex/internal/store"
)

// EmojiEntry is one selectable emoji item shown in the visual picker and inline suggestions.
type EmojiEntry struct {
	Name     string // Slack shortcode without colons (e.g. "thumbsup", "gratitude-thank-you")
	Glyph    string // Rendered Unicode glyph (e.g. "👍") or "🎨" for custom workspace images
	IsCustom bool
	Popular  bool
}

var popularEmojiOrder = []string{
	"thumbsup", "heart", "joy", "tada", "rocket", "eyes", "white_check_mark", "pray",
	"fire", "thinking_face", "100", "raised_hands", "sparkles", "battery", "thumbsdown",
	"sweat_smile", "saluting_face", "exploding_head", "clap", "wave", "muscle", "bulb",
	"warning", "rotating_light", "sob", "smile", "wink", "slightly_smiling_face",
	"partying_face", "sunglasses", "shrug", "facepalm", "heart_eyes", "ok_hand",
	"handshake", "zap", "trophy", "coffee", "bug", "hammer_and_wrench", "thread",
	"x", "green_circle", "yellow_circle", "red_circle", "star", "dart", "checkered_flag",
}

var (
	customAliasMu     sync.RWMutex
	activeEmojiTeam   string
	customAliases     = map[string]string{} // "teamID/name" -> unicode glyph
	customEmojiURLs   = map[string]string{} // "teamID/name" -> image URL
	customEmojiGlyphs = map[string]string{} // "teamID/name" -> Kitty placeholder string
)

func emojiTeamKey(teamID, name string) string {
	return teamID + "/" + strings.ToLower(name)
}

// SetActiveEmojiTeam sets the active workspace team ID used for unscoped custom emoji lookups.
func SetActiveEmojiTeam(teamID string) {
	customAliasMu.Lock()
	activeEmojiTeam = teamID
	customAliasMu.Unlock()
}

// SetCustomEmojiGlyphForTeam registers a rendered 2x1 Kitty Unicode Placeholder string
// scoped to a specific workspace team ID so custom emojis never collide across workspaces.
func SetCustomEmojiGlyphForTeam(teamID, name, glyph string) {
	customAliasMu.Lock()
	customEmojiGlyphs[emojiTeamKey(teamID, name)] = glyph
	customAliasMu.Unlock()
}

// SetCustomEmojiGlyph registers a rendered Kitty glyph for the currently active workspace.
func SetCustomEmojiGlyph(name, glyph string) {
	customAliasMu.Lock()
	customEmojiGlyphs[emojiTeamKey(activeEmojiTeam, name)] = glyph
	customAliasMu.Unlock()
}

// CustomEmojiURLForTeam returns the image URL for a workspace custom emoji scoped to teamID.
func CustomEmojiURLForTeam(teamID, name string) string {
	customAliasMu.RLock()
	u := customEmojiURLs[emojiTeamKey(teamID, name)]
	if u == "" && teamID != "" {
		u = customEmojiURLs[emojiTeamKey("", name)]
	}
	customAliasMu.RUnlock()
	return u
}

// CustomEmojiURL returns the image URL for a custom emoji in the active workspace.
func CustomEmojiURL(name string) string {
	customAliasMu.RLock()
	tid := activeEmojiTeam
	customAliasMu.RUnlock()
	return CustomEmojiURLForTeam(tid, name)
}

// HasCustomEmojiGlyphForTeam reports whether a workspace custom emoji already has a transmitted Kitty glyph.
func HasCustomEmojiGlyphForTeam(teamID, name string) bool {
	customAliasMu.RLock()
	_, ok := customEmojiGlyphs[emojiTeamKey(teamID, name)]
	customAliasMu.RUnlock()
	return ok
}

// HasCustomEmojiGlyph reports whether a custom emoji in the active workspace has a transmitted Kitty glyph.
func HasCustomEmojiGlyph(name string) bool {
	customAliasMu.RLock()
	tid := activeEmojiTeam
	customAliasMu.RUnlock()
	return HasCustomEmojiGlyphForTeam(tid, name)
}

// ExtractCustomEmojiNames returns all custom workspace emoji names referenced in a message
// (text, reactions, attachments, and Block Kit JSON).
func ExtractCustomEmojiNames(msg store.Message) []string {
	seen := make(map[string]bool)
	var out []string
	addIfCustom := func(name string) {
		low := strings.ToLower(strings.Trim(name, ":"))
		if low == "" || seen[low] {
			return
		}
		if CustomEmojiURLForTeam(msg.TeamID, low) != "" {
			seen[low] = true
			out = append(out, low)
		}
	}
	scanText := func(s string) {
		if !strings.Contains(s, ":") {
			return
		}
		for _, m := range reShortcode.FindAllStringSubmatch(s, -1) {
			if len(m) >= 2 {
				addIfCustom(m[1])
			}
		}
	}
	scanText(msg.Text)
	for _, r := range msg.Reactions {
		addIfCustom(r.Name)
	}
	for _, a := range msg.Attachments {
		scanText(a.Pretext)
		scanText(a.Title)
		scanText(a.Text)
		scanText(a.Footer)
		for _, f := range a.Fields {
			scanText(f.Title)
			scanText(f.Value)
		}
		for _, blk := range a.Blocks {
			scanText(string(blk))
		}
	}
	reBlockEmoji := regexp.MustCompile(`"type"\s*:\s*"emoji"[^}]*"name"\s*:\s*"([^"]+)"`)
	for _, blk := range msg.Blocks {
		raw := string(blk)
		scanText(raw)
		for _, m := range reBlockEmoji.FindAllStringSubmatch(raw, -1) {
			if len(m) >= 2 {
				addIfCustom(m[1])
			}
		}
	}
	return out
}

// BuildEmojiCatalog registers workspace aliases and custom image URLs scoped by TeamID
// and returns a sorted, deduplicated visual catalog of standard + custom Slack emojis.
func BuildEmojiCatalog(custom []store.CustomEmoji) []EmojiEntry {
	aliasMap := make(map[string]string)
	urlMap := make(map[string]string)
	for _, ce := range custom {
		key := emojiTeamKey(ce.TeamID, ce.Name)
		fallbackKey := emojiTeamKey("", ce.Name)
		if ce.AliasFor != "" {
			if g, ok := slackEmojis[strings.ToLower(ce.AliasFor)]; ok {
				aliasMap[key] = g
				if _, exists := aliasMap[fallbackKey]; !exists {
					aliasMap[fallbackKey] = g
				}
			}
		} else if ce.URL != "" {
			urlMap[key] = ce.URL
			if _, exists := urlMap[fallbackKey]; !exists {
				urlMap[fallbackKey] = ce.URL
			}
		}
	}
	customAliasMu.Lock()
	customAliases = aliasMap
	customEmojiURLs = urlMap
	customAliasMu.Unlock()

	seen := make(map[string]bool)
	catalog := make([]EmojiEntry, 0, len(slackEmojis)+len(custom))

	// 1. Curated popular emojis first so the picker opens with immediately useful glyphs.
	for _, name := range popularEmojiOrder {
		if g, ok := slackEmojis[name]; ok && !seen[name] {
			seen[name] = true
			catalog = append(catalog, EmojiEntry{Name: name, Glyph: g, Popular: true})
		}
	}

	// 2. Remaining built-in standard Unicode emojis (deduplicated by glyph so aliases don't clutter).
	usedGlyphs := make(map[string]bool)
	for _, e := range catalog {
		usedGlyphs[e.Glyph] = true
	}
	stdNames := make([]string, 0, len(slackEmojis))
	for name := range slackEmojis {
		stdNames = append(stdNames, name)
	}
	sort.Strings(stdNames)
	for _, name := range stdNames {
		if seen[name] {
			continue
		}
		g := slackEmojis[name]
		if usedGlyphs[g] {
			continue
		}
		seen[name] = true
		usedGlyphs[g] = true
		catalog = append(catalog, EmojiEntry{Name: name, Glyph: g})
	}

	// 3. Workspace custom emojis from emoji.list.
	sort.Slice(custom, func(i, j int) bool { return custom[i].Name < custom[j].Name })
	for _, ce := range custom {
		if seen[ce.Name] {
			continue
		}
		seen[ce.Name] = true
		glyph := "🎨"
		if ce.AliasFor != "" {
			if g, ok := slackEmojis[strings.ToLower(ce.AliasFor)]; ok {
				glyph = g
			}
		}
		catalog = append(catalog, EmojiEntry{
			Name:     ce.Name,
			Glyph:    glyph,
			IsCustom: true,
		})
	}

	return catalog
}

// FilterEmojis searches the visual catalog by name prefix, substring, or literal Unicode glyph.
func FilterEmojis(catalog []EmojiEntry, query string, limit int) []EmojiEntry {
	q := strings.ToLower(strings.TrimSpace(strings.Trim(query, ":")))
	if q == "" {
		if limit > 0 && len(catalog) > limit {
			return catalog[:limit]
		}
		return catalog
	}

	var prefix, substr []EmojiEntry
	for _, e := range catalog {
		nl := strings.ToLower(e.Name)
		switch {
		case e.Glyph == q || strings.HasPrefix(nl, q):
			prefix = append(prefix, e)
		case strings.Contains(nl, q):
			substr = append(substr, e)
		}
	}
	out := append(prefix, substr...)
	if limit > 0 && len(out) > limit {
		return out[:limit]
	}
	return out
}

// LookupEmoji returns the Unicode emoji for a Slack shortcode (with optional skin-tone suffix),
// or ":name:" if it's an unknown custom workspace emoji.
func LookupEmoji(name string) string {
	customAliasMu.RLock()
	teamID := activeEmojiTeam
	customAliasMu.RUnlock()
	return LookupEmojiForTeam(teamID, name)
}

// LookupEmojiForTeam resolves a shortcode in the workspace that owns the row.
func LookupEmojiForTeam(teamID, name string) string {
	raw := strings.Trim(name, ":")
	base := raw
	tone := ""
	if idx := strings.Index(raw, "::skin-tone-"); idx != -1 {
		base = raw[:idx]
		toneKey := strings.TrimPrefix(raw[idx+2:], ":")
		tone = skinTones[toneKey]
	}
	lower := strings.ToLower(base)
	if u, ok := slackEmojis[lower]; ok {
		return u + tone
	}
	customAliasMu.RLock()
	key := emojiTeamKey(teamID, lower)
	aliased, ok := customAliases[key]
	if !ok && teamID != "" {
		aliased, ok = customAliases[emojiTeamKey("", lower)]
	}
	glyph, hasGlyph := customEmojiGlyphs[key]
	if !hasGlyph && teamID != "" {
		glyph, hasGlyph = customEmojiGlyphs[emojiTeamKey("", lower)]
	}
	customAliasMu.RUnlock()
	if ok {
		return aliased + tone
	}
	if hasGlyph {
		return glyph
	}
	return ":" + raw + ":"
}

// ReplaceEmojis replaces recognized :shortcode: tokens in text with Unicode emojis
// or transmitted custom workspace emoji images.
func ReplaceEmojis(text string) string {
	if !strings.Contains(text, ":") {
		return text
	}
	return reShortcode.ReplaceAllStringFunc(text, func(match string) string {
		m := reShortcode.FindStringSubmatch(match)
		if len(m) < 2 {
			return match
		}
		lower := strings.ToLower(m[1])
		u, ok := slackEmojis[lower]
		if !ok {
			customAliasMu.RLock()
			key := emojiTeamKey(activeEmojiTeam, lower)
			u, ok = customAliases[key]
			if !ok && activeEmojiTeam != "" {
				u, ok = customAliases[emojiTeamKey("", lower)]
			}
			if !ok {
				u, ok = customEmojiGlyphs[key]
				if !ok && activeEmojiTeam != "" {
					u, ok = customEmojiGlyphs[emojiTeamKey("", lower)]
				}
			}
			customAliasMu.RUnlock()
		}
		if ok {
			if len(m) >= 3 && m[2] != "" && !strings.HasPrefix(u, "\x1b[") {
				return u + skinTones[m[2]]
			}
			return u
		}
		return match
	})
}

var reShortcode = regexp.MustCompile(`:([a-z0-9_+-]+):(?::(skin-tone-[2-6]):)?`)

var skinTones = map[string]string{
	"skin-tone-2": "🏻",
	"skin-tone-3": "🏼",
	"skin-tone-4": "🏽",
	"skin-tone-5": "🏾",
	"skin-tone-6": "🏿",
}

// slackEmojis maps standard Slack shortcodes to Unicode emojis.
var slackEmojis = map[string]string{
	// Reactions & gestures
	"+1": "👍", "thumbsup": "👍",
	"-1": "👎", "thumbsdown": "👎",
	"ok_hand": "👌", "clap": "👏", "raised_hands": "🙌", "pray": "🙏",
	"wave": "👋", "muscle": "💪", "point_up": "☝️", "point_down": "👇",
	"point_left": "👈", "point_right": "👉", "v": "✌️", "crossed_fingers": "🤞",
	"metal": "🤘", "call_me_hand": "🤙", "handshake": "🤝", "writing_hand": "✍️",
	"saluting_face": "🫡", "fist": "✊", "facepunch": "👊", "punch": "👊",
	"raised_hand": "✋", "pinched_fingers": "🤌", "pinching_hand": "🤏", "middle_finger": "🖕",
	"shrug": "🤷", "man-shrugging": "🤷‍♂️", "woman-shrugging": "🤷‍♀️",
	"facepalm": "🤦", "man-facepalming": "🤦‍♂️", "woman-facepalming": "🤦‍♀️",
	"bow": "🙇", "eyes": "👀", "eye": "👁️", "brain": "🧠", "ear": "👂",

	// Faces & emotions
	"smile": "😄", "grinning": "😀", "smiley": "😃", "grin": "😁",
	"laughing": "😆", "satisfied": "😆", "sweat_smile": "😅", "rofl": "🤣",
	"rolling_on_the_floor_laughing": "🤣", "face_with_tears_of_joy": "😂",
	"joy": "😂", "slightly_smiling_face": "🙂", "upside_down_face": "🙃",
	"melting_face": "🫠", "wink": "😉", "blush": "😊", "innocent": "😇",
	"smiling_face_with_3_hearts": "🥰", "heart_eyes": "😍", "star-struck": "🤩",
	"star_struck": "🤩", "kissing_heart": "😘", "yum": "😋", "stuck_out_tongue": "😛",
	"stuck_out_tongue_winking_eye": "😜", "zany_face": "🤪", "stuck_out_tongue_closed_eyes": "😝",
	"money_mouth_face": "🤑", "hugs": "🤗", "hugging_face": "🤗",
	"hand_over_mouth": "🤭", "shushing_face": "🤫", "thinking_face": "🤔", "thinking": "🤔",
	"zipper_mouth_face": "🤐", "raised_eyebrow": "🤨", "neutral_face": "😐",
	"expressionless": "😑", "no_mouth": "😶", "smirk": "😏", "unamused": "😒",
	"roll_eyes": "🙄", "grimacing": "😬", "relieved": "😌", "pensive": "😔",
	"sleepy": "😪", "sleeping": "😴", "drooling_face": "🤤", "mask": "😷",
	"face_with_thermometer": "🤒", "face_with_head_bandage": "🤕", "nauseated_face": "🤢",
	"vomiting_face": "🤮", "sneezing_face": "🤧", "hot_face": "🥵", "cold_face": "🥶",
	"woozy_face": "🥴", "dizzy_face": "😵", "exploding_head": "🤯", "cowboy_hat_face": "🤠",
	"partying_face": "🥳", "disguised_face": "🥸", "sunglasses": "😎", "nerd_face": "🤓",
	"monocle_face": "🧐", "confused": "😕", "worried": "😟", "slightly_frowning_face": "🙁",
	"frowning_face": "☹️", "open_mouth": "😮", "hushed": "😯", "astonished": "😲",
	"flushed": "😳", "pleading_face": "🥺", "holding_back_tears": "🥹",
	"frowning": "😦", "anguished": "😧", "fearful": "😨", "cold_sweat": "😰",
	"disappointed_relieved": "😥", "cry": "😢", "sob": "😭", "scream": "😱",
	"confounded": "😖", "persevere": "😣", "disappointed": "😞", "sweat": "😓",
	"weary": "😩", "tired_face": "😫", "yawning_face": "🥱", "triumph": "😤",
	"rage": "😡", "angry": "😠", "cursing_face": "🤬", "smiling_imp": "😈",
	"imp": "👿", "skull": "💀", "skull_and_crossbones": "☠️", "hankey": "💩",
	"poop": "💩", "clown_face": "🤡", "ghost": "👻", "alien": "👽", "robot_face": "🤖",
	"robot": "🤖", "see_no_evil": "🙈", "hear_no_evil": "🙉", "speak_no_evil": "🙊",
	"dotted_line_face": "🫥", "peeking_eye": "🫣", "face_with_peeking_eye": "🫣",
	"shaking_face": "🫨", "sweat_drops": "💦",

	// Hearts & symbols
	"heart": "❤️", "red_heart": "❤️", "orange_heart": "🧡", "yellow_heart": "💛",
	"green_heart": "💚", "blue_heart": "💙", "purple_heart": "💜", "black_heart": "🖤",
	"white_heart": "🤍", "brown_heart": "🤎", "pink_heart": "🩷", "broken_heart": "💔",
	"two_hearts": "💕", "sparkling_heart": "💖", "heartpulse": "💗", "heartbeat": "💓",
	"revolving_hearts": "💞", "cupid": "💘", "100": "💯", "anger": "💢", "boom": "💥",
	"collision": "💥", "dizzy": "💫", "dash": "💨", "speech_balloon": "💬",
	"thought_balloon": "💭", "zzz": "💤",

	// Status, checks, alerts & dev workflow
	"white_check_mark": "✅", "heavy_check_mark": "✔️", "ballot_box_with_check": "☑️",
	"x": "❌", "negative_squared_cross_mark": "❎", "heavy_multiplication_x": "✖️",
	"warning": "⚠️", "no_entry": "⛔", "no_entry_sign": "🚫", "stop_sign": "🛑",
	"bangbang": "‼️", "interrobang": "⁉️", "question": "❓", "grey_question": "❔",
	"exclamation": "❗", "heavy_exclamation_mark": "❗", "grey_exclamation": "❕",
	"sos": "🆘", "rotating_light": "🚨", "bell": "🔔", "no_bell": "🔕",
	"mega": "📣", "loudspeaker": "📢",
	"red_circle": "🔴", "orange_circle": "🟠", "yellow_circle": "🟡",
	"green_circle": "🟢", "large_blue_circle": "🔵", "blue_circle": "🔵",
	"purple_circle": "🟣", "white_circle": "⚪", "black_circle": "⚫",
	"large_green_square": "🟩", "large_yellow_square": "🟨", "large_red_square": "🟥",
	"small_blue_diamond": "🔹", "small_orange_diamond": "🔸",
	"arrow_right": "➡️", "arrow_left": "⬅️", "arrow_up": "⬆️", "arrow_down": "⬇️",
	"arrow_upper_right": "↗️", "arrow_lower_right": "↘️", "arrows_counterclockwise": "🔄",
	"repeat": "🔁", "twisted_rightwards_arrows": "🔀", "fast_forward": "⏩", "rewind": "⏪",
	"information_source": "ℹ️", "new": "🆕", "up": "🆙", "cool": "🆒", "free": "🆓", "ok": "🆗",
	"soon": "🔜", "top": "🔝", "back": "🔙", "end": "🔚", "on": "🔛",
	"zero": "0️⃣", "one": "1️⃣", "two": "2️⃣", "three": "3️⃣", "four": "4️⃣",
	"five": "5️⃣", "six": "6️⃣", "seven": "7️⃣", "eight": "8️⃣", "nine": "9️⃣", "keycap_ten": "🔟",
	"plus": "➕", "heavy_plus_sign": "➕", "heavy_minus_sign": "➖",

	// Celebration, energy & nature
	"tada": "🎉", "confetti_ball": "🎊", "balloon": "🎈", "sparkles": "✨",
	"star": "⭐", "star2": "🌟", "dizzy_star": "💫", "zap": "⚡", "fire": "🔥",
	"flame": "🔥", "rocket": "🚀", "trophy": "🏆", "medal": "🏅",
	"first_place_medal": "🥇", "second_place_medal": "🥈", "third_place_medal": "🥉",
	"crown": "👑", "gem": "💎", "dart": "🎯", "magic_wand": "🪄",
	"sunny": "☀️", "cloud": "☁️", "partly_sunny": "⛅", "rain_cloud": "🌧️",
	"snowflake": "❄️", "rainbow": "🌈", "earth_americas": "🌎", "globe_with_meridians": "🌐",
	"seedling": "🌱", "evergreen_tree": "🌲", "cactus": "🌵", "four_leaf_clover": "🍀",
	"rose": "🌹", "sunflower": "🌻", "hibiscus": "🌺", "cherry_blossom": "🌸",

	// Work, tech, objects & tools
	"computer": "💻", "laptop": "💻", "desktop_computer": "🖥️", "keyboard": "⌨️",
	"iphone": "📱", "telephone_receiver": "📞", "headphones": "🎧", "microphone": "🎤",
	"battery": "🔋", "electric_plug": "🔌", "bulb": "💡", "flashlight": "🔦",
	"wrench": "🔧", "hammer": "🔨", "hammer_and_wrench": "🛠️", "gear": "⚙️",
	"nut_and_bolt": "🔩", "link": "🔗", "paperclip": "📎", "pushpin": "📌",
	"round_pushpin": "📍", "scissors": "✂️", "lock": "🔒", "unlock": "🔓",
	"key": "🔑", "old_key": "🗝️", "shield": "🛡️", "mag": "🔍", "mag_right": "🔎",
	"memo": "📝", "pencil": "📝", "pencil2": "✏️", "page_facing_up": "📄",
	"page_with_curl": "📃", "bookmark": "🔖", "bookmark_tabs": "📑",
	"books": "📚", "book": "📖", "notebook": "📓", "ledger": "📒",
	"file_folder": "📁", "open_file_folder": "📂", "card_index_dividers": "🗂️",
	"calendar": "📆", "date": "📅", "spiral_calendar_pad": "🗓️",
	"clipboard": "📋", "bar_chart": "📊", "chart_with_upwards_trend": "📈",
	"chart_with_downwards_trend": "📉", "inbox_tray": "📥", "outbox_tray": "📤",
	"package": "📦", "email": "📧", "envelope": "✉️", "mailbox": "📫",
	"wastebasket": "🗑️", "hourglass": "⌛", "hourglass_flowing_sand": "⏳",
	"watch": "⌚", "alarm_clock": "⏰", "stopwatch": "⏱️", "timer_clock": "⏲️",
	"clock1": "🕐", "clock2": "🕑", "clock3": "🕒", "clock4": "🕓",
	"moneybag": "💰", "dollar": "💵", "credit_card": "💳", "receipt": "🧾",
	"chart": "💹", "shopping_cart": "🛒", "gift": "🎁", "ticket": "🎫",
	"construction": "🚧", "traffic_light": "🚥", "ship": "🚢", "airplane": "✈️",
	"car": "🚗", "bike": "🚲", "house": "🏠", "office": "🏢", "factory": "🏭",
	"bank": "🏦", "hospital": "🏥", "flag": "🚩", "triangular_flag_on_post": "🚩",
	"checkered_flag": "🏁", "white_flag": "🏳️", "pirate_flag": "🏴‍☠️",
	"test_tube": "🧪", "petri_dish": "🧫", "microscope": "🔬", "telescope": "🔭",
	"satellite": "📡", "pill": "💊", "broom": "🧹", "soap": "🧼", "sponge": "🧽",
	"fire_extinguisher": "🧯", "toolbox": "🧰", "magnet": "🧲", "ladder": "🪜",
	"mirror": "🪞", "window": "🪟", "compass": "🧭", "map": "🗺️",

	// Animals & bugs
	"bug": "🐛", "beetle": "🪲", "ant": "🐜", "bee": "🐝", "honeybee": "🐝",
	"ladybug": "🐞", "spider": "🕷️", "butterfly": "🦋", "snail": "🐌", "turtle": "🐢",
	"snake": "🐍", "dog": "🐶", "cat": "🐱", "fox_face": "🦊", "bear": "🐻",
	"panda_face": "🐼", "lion_face": "🦁", "tiger": "🐯", "unicorn_face": "🦄",
	"unicorn": "🦄", "horse": "🐴", "pig": "🐷", "cow": "🐮", "chicken": "🐔",
	"penguin": "🐧", "bird": "🐦", "eagle": "🦅", "owl": "🦉", "duck": "🦆",
	"whale": "🐳", "dolphin": "🐬", "shark": "🦈", "octopus": "🐙", "crab": "🦀",
	"lobster": "🦞", "shrimp": "🦐", "goat": "🐐", "llama": "🦙", "sloth": "🦥",
	"otter": "🦦", "raccoon": "🦝", "t-rex": "🦖", "sauropod": "🦕",

	// Food & drink
	"coffee": "☕", "tea": "🍵", "beer": "🍺", "beers": "🍻", "wine_glass": "🍷",
	"cocktail": "🍸", "champagne": "🍾", "clinking_glasses": "🥂", "cup_with_straw": "🥤",
	"pizza": "🍕", "hamburger": "🍔", "fries": "🍟", "hotdog": "🌭", "taco": "🌮",
	"burrito": "🌯", "ramen": "🍜", "sushi": "🍣", "bento": "🍱", "curry": "🍛",
	"spaghetti": "🍝", "salad": "🥗", "sandwich": "🥪", "cake": "🍰", "birthday": "🎂",
	"cupcake": "🧁", "cookie": "🍪", "doughnut": "🍩", "chocolate_bar": "🍫",
	"icecream": "🍦", "popcorn": "🍿", "apple": "🍎", "green_apple": "🍏",
	"banana": "🍌", "grapes": "🍇", "strawberry": "🍓", "peach": "🍑", "cherries": "🍒",
	"avocado": "🥑", "hot_pepper": "🌶️", "egg": "🥚", "bacon": "🥓", "pancakes": "🥞",
	"croissant": "🥐", "bagel": "🥯", "pretzel": "🥨", "cheese_wedge": "🧀",

	// Common Slack custom/alias equivalents
	"shipit": "🚀", "lgtm": "✅", "thankyou": "🙏", "thanks": "🙏",
	"chefskiss": "🤌", "chefs-kiss": "🤌", "this": "☝️", "plus1": "👍",
	"party_parrot": "🦜", "parrot": "🦜", "dumpster_fire": "🔥", "stonks": "📈",
	"thumbsup_all": "👍", "heavy_check": "✔️", "checkmark": "✅", "green_check": "✅",
	"red_x": "❌", "thread": "🧵", "spools": "🧵", "yarn": "🧶",
}
