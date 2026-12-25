package match

import "strings"

func set(lists ...string) map[string]bool {
	out := map[string]bool{}
	for _, list := range lists {
		for _, word := range strings.Fields(list) {
			out[word] = true
		}
	}
	return out
}

// words spoken to Vector rather than about anything. Never counted.
var address = set("hey hi ok okay vector robot please now just um uh so well thanks")

// small words that say nothing about which command is meant.
// Question words, "i'm" and "and" are left out on purpose: "i'm home" isn't "go home",
// and "turn around and go home" is two commands.
var filler = set("the a an to of at in on my your you me i it can could would will want need like let's lets go do get for with up some")

const (
	questionWords = "what what's whats what're is it's its are how how's who who's when where where's whats tell know do does"
	numberWords   = "zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen twenty thirty forty fourty fifty sixty seventy eighty ninety hundred half quarter"
	dayWords      = "today tonight tomorrow yesterday day after this afternoon morning evening week weekend monday tuesday wednesday thursday friday saturday sunday"
	moveWords     = "move drive roll go turn take make look bit little"
)

// extra is what a command is expected to come with besides its phrases.
type extra struct {
	words map[string]bool
	// digits count as expected
	numbers bool
	// after one of these words, up to openLen words can be anything (a name, a place)
	open    map[string]bool
	openLen int
}

// these end a name or a place
var openEnds = set("and then also but because while please")

func (e extra) expected(words []string) []bool {
	out := make([]bool, len(words))
	left := 0
	for i, word := range words {
		if openEnds[word] {
			left = 0
		}
		if left > 0 {
			out[i] = true
			left--
		}
		if e.words[word] || (e.numbers && isNumber(word)) {
			out[i] = true
		}
		if e.open[word] {
			out[i] = true
			left = e.openLen
		}
	}
	return out
}

func isNumber(word string) bool {
	for _, r := range word {
		if r < '0' || r > '9' {
			return false
		}
	}
	return word != ""
}

var commandExtras = map[string]extra{
	"intent_names_username_extend": {words: set("name name's names is"), open: set("is name's"), openLen: 3},
	"intent_weather_extend": {
		words:   set(questionWords, dayWords, "outside going be there forecast report right currently looking nice good bad cold hot warm"),
		open:    set("in for at near"),
		openLen: 4,
	},
	"intent_names_ask":              {words: set(questionWords, "remember")},
	"intent_imperative_eyecolor":    {words: set("eye eyes color colour set turn make purple blue sapphire yellow teal tell green lime orange different")},
	"intent_character_age":          {words: set(questionWords)},
	"intent_explore_start":          {words: set("explore exploring around start look")},
	"intent_system_charger":         {words: set("find charger charging back dock sit")},
	"intent_system_sleep":           {words: set("sleep asleep fall time")},
	"intent_greeting_goodmorning":   {words: set("good")},
	"intent_greeting_goodnight":     {words: set("good")},
	"intent_greeting_goodbye":       {words: set("say")},
	"intent_seasonal_happynewyear":  {words: set("happy new year")},
	"intent_seasonal_happyholidays": {words: set("happy merry christmas holiday holidays")},
	"intent_amazon_signin":          {words: set("sign alexa out")},
	"intent_imperative_forward":     {words: set(moveWords, "forward forwards")},
	"intent_imperative_turnaround":  {words: set(moveWords, "spin")},
	"intent_imperative_turnleft":    {words: set(moveWords, "left")},
	"intent_imperative_turnright":   {words: set(moveWords, "right")},
	"intent_play_rollcube":          {words: set("roll cube")},
	"intent_play_popawheelie":       {words: set("pop wheelie wheel stand")},
	"intent_play_fistbump":          {words: set("give fist bump fistbump")},
	"intent_play_blackjack":         {words: set("play blackjack game jack")},
	"intent_imperative_affirmative": {words: set("i'm yeah that's")},
	"intent_photo_take_extend":      {words: set("take photo picture selfie another"), open: set("of"), openLen: 3},
	"intent_imperative_praise":      {words: set(questionWords, "you're that that's were job boy girl work very really pretty")},
	"intent_imperative_abuse":       {words: set(questionWords, "you're that that's were job boy girl work very really")},
	"intent_imperative_apologize":   {words: set("i'm im am say very really")},
	"intent_imperative_backup":      {words: set(moveWords, "back backwards backward")},
	"intent_imperative_volumedown":  {words: set("turn volume down bit little lower make speak be")},
	"intent_imperative_volumeup":    {words: set("turn volume up bit little make speak be")},
	"intent_imperative_lookatme":    {words: set("look stare")},
	"intent_imperative_volumelevel_extend": {
		words:   set(numberWords, "set turn make change volume level low quiet medium normal regular high loud mute nothing silent off maximum minimum max percent"),
		numbers: true,
	},
	"intent_greeting_hello":           {words: set("doing today feeling there say")},
	"intent_imperative_come":          {words: set("over")},
	"intent_imperative_love":          {words: set("much too")},
	"intent_knowledge_promptquestion": {words: set("have ask start")},
	"intent_clock_checktimer":         {words: set("timer")},
	"intent_global_stop_extend":       {words: set("timer timers clock")},
	"intent_clock_settimer_extend": {
		words:   set(numberWords, "set start timer time and second seconds minute minutes hour hours long"),
		numbers: true,
	},
	"intent_clock_time":                   {words: set(questionWords, "time clock")},
	"intent_imperative_quiet":             {words: set("be keep stay stop that being down dancing talking")},
	"intent_imperative_dance":             {words: set("dance beat music start")},
	"intent_play_pickupcube":              {words: set("pick cube")},
	"intent_imperative_fetchcube":         {words: set("bring fetch cube")},
	"intent_imperative_findcube":          {words: set(questionWords, "find cube look")},
	"intent_play_anytrick":                {words: set("show something trick tricks")},
	"intent_message_recordmessage_extend": {words: set("record message leave"), open: set("for"), openLen: 3},
	"intent_message_playmessage_extend":   {words: set("play message messages"), open: set("for from"), openLen: 3},
	"intent_play_keepaway":                {words: set("play game")},
}
