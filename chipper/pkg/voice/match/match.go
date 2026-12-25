// Package match decides whether a sentence is one of Vector's built-in commands.
package match

import (
	"strings"

	"github.com/kercre123/wire-pod/chipper/pkg/vars"
)

// RecommendedThreshold is a sensible limit for people who turn scoring on.
const RecommendedThreshold = 0.7

type Options struct {
	// 0 turns scoring off: the first command with a phrase anywhere in the sentence wins
	Threshold float64
	// intent name -> vars.CommandKeep, vars.CommandAgent or vars.CommandOff
	Commands map[string]string
	// STT language. Scoring needs word lists, which only exist for English,
	// so other languages keep the first-match behavior.
	Language string
}

type Result struct {
	// true if the built-in command should run
	Matched bool
	// the winning command, also filled in when it was too weak or was given to the agent
	Intent string
	Phrase string
	// how much of the sentence the command covers, 0 to 1. Always 1 for an exact phrase.
	// Not filled in for a loose match when scoring is off.
	Score float64
	Exact bool
	// true if the command won but its setting says the agent should have it
	GivenToAgent bool
}

// Scores reports whether these options use scoring rather than first match.
func (o Options) Scores() bool {
	return o.Threshold > 0 && strings.HasPrefix(strings.ToLower(o.Language), "en")
}

// Decide picks the built-in command for a sentence, if there is one.
func Decide(text string, intents []vars.JsonIntent, opts Options) Result {
	text = strings.ToLower(text)
	res := exact(text, intents, opts)
	if res.Intent == "" {
		if opts.Scores() {
			res = best(text, intents, opts)
			res.Matched = res.Intent != "" && res.Score >= opts.Threshold
		} else {
			res = first(text, intents, opts)
		}
	}
	if res.Matched && opts.Commands[res.Intent] == vars.CommandAgent {
		res.Matched = false
		res.GivenToAgent = true
	}
	return res
}

func exact(text string, intents []vars.JsonIntent, opts Options) Result {
	clean := normalize(text)
	for _, in := range intents {
		if opts.Commands[in.Name] == vars.CommandOff {
			continue
		}
		for _, phrase := range in.Keyphrases {
			phrase = strings.ToLower(phrase)
			// when scoring, "Go to sleep." is as exact as "go to sleep"
			if text == phrase || (opts.Scores() && clean != "" && clean == normalize(phrase)) {
				return Result{Matched: true, Intent: in.Name, Phrase: phrase, Score: 1, Exact: true}
			}
		}
	}
	return Result{}
}

func first(text string, intents []vars.JsonIntent, opts Options) Result {
	for _, in := range intents {
		if in.RequireExactMatch || opts.Commands[in.Name] == vars.CommandOff {
			continue
		}
		for _, phrase := range in.Keyphrases {
			phrase = strings.ToLower(phrase)
			if strings.Contains(text, phrase) {
				return Result{Matched: true, Intent: in.Name, Phrase: phrase}
			}
		}
	}
	return Result{}
}

func best(text string, intents []vars.JsonIntent, opts Options) Result {
	clean := normalize(text)
	var top Result
	topCovered := 0.0
	for _, in := range intents {
		if in.RequireExactMatch || opts.Commands[in.Name] == vars.CommandOff {
			continue
		}
		score, covered, phrase := scoreIntent(clean, in)
		// on a tie, prefer the command that explains more letters, then the earlier one
		if score > top.Score || (score == top.Score && covered > topCovered) {
			top = Result{Intent: in.Name, Phrase: phrase, Score: score}
			topCovered = covered
		}
	}
	return top
}

// an unknown word weighs at least this many letters, so a short one ("tv") still counts
const minUnknownWord = 5

// scoreIntent returns covered / (covered + unexplained), in letters.
//
// Every phrase of the command found in the sentence covers its letters. What is left is
// unexplained, except filler words and the words this command is expected to come with
// (a timer's length, a city). Many phrases are cut-off words, because they catch what the
// speech-to-text mishears, so a word can be partly covered.
func scoreIntent(clean string, in vars.JsonIntent) (score, coveredLetters float64, longest string) {
	marks := make([]bool, len(clean))
	for _, phrase := range in.Keyphrases {
		phrase = normalize(phrase)
		if phrase == "" {
			continue
		}
		for from := 0; ; {
			at := strings.Index(clean[from:], phrase)
			if at == -1 {
				break
			}
			at += from
			for i := at; i < at+len(phrase); i++ {
				marks[i] = true
			}
			if len(phrase) > len(longest) {
				longest = phrase
			}
			from = at + 1
		}
	}
	if longest == "" {
		return 0, 0, ""
	}

	extras := commandExtras[in.Name]
	words := strings.Split(clean, " ")
	expected := extras.expected(words)

	var covered, coveredFiller, unexplained, looseFiller float64
	pos := 0
	for i, word := range words {
		hit := 0
		for _, m := range marks[pos : pos+len(word)] {
			if m {
				hit++
			}
		}
		pos += len(word) + 1
		size := float64(len(word))
		weight := max(size, minUnknownWord)

		switch {
		case hit == 0 && (expected[i] || address[word]):
		case hit == 0 && filler[word]:
			looseFiller += size
		case hit == 0:
			unexplained += weight
		default:
			if filler[word] {
				coveredFiller += float64(hit)
				continue
			}
			covered += float64(hit)
			if expected[i] {
				continue
			}
			if rest := size - float64(hit); float64(hit)*2 >= size {
				unexplained += rest / 2
			} else {
				unexplained += weight - float64(hit)
			}
		}
	}
	if covered == 0 {
		// The phrase itself is only filler ("how are you", "at me"),
		// so the filler around it can't be ignored either.
		covered = coveredFiller
		unexplained += looseFiller
	}
	if covered == 0 {
		return 0, 0, longest
	}
	return covered / (covered + unexplained), covered, longest
}

// normalize lowercases, drops punctuation other than apostrophes and squeezes spaces.
func normalize(text string) string {
	text = strings.Map(func(r rune) rune {
		switch r {
		case '’', '‘':
			return '\''
		case '.', ',', '!', '?', ';', ':', '"', '“', '”', '-', '…':
			return ' '
		}
		return r
	}, strings.ToLower(text))
	return strings.Join(strings.Fields(text), " ")
}
