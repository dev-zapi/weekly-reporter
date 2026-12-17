package reportannotations

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
)

var (
	ErrInvalidAnchor   = errors.New("Choose a block or an unambiguous quote in the final report")
	ErrAnchorConflict  = errors.New("The selected block has changed. Reload the final report and select the anchor again.")
	ErrAmbiguousAnchor = errors.New("The quote matches multiple places. Supply its block index or more context.")
)

// Target selects a block, a range within it, or a Markdown source quote.
// Range offsets count Unicode code points in the normalized block text.
type Target struct {
	BlockIndex *int   `json:"blockIndex"`
	BlockID    string `json:"blockId"`
	Start      *int   `json:"start"`
	End        *int   `json:"end"`
	Exact      string `json:"exact"`
	Prefix     string `json:"prefix"`
	Suffix     string `json:"suffix"`
}

type Selector struct {
	Kind   string `json:"kind"`
	Exact  string `json:"exact"`
	Prefix string `json:"prefix"`
	Suffix string `json:"suffix"`
}

type Anchor struct {
	Block              Block    `json:"block"`
	Selector           Selector `json:"selector"`
	SectionFingerprint string   `json:"sectionFingerprint,omitempty"`
}

type Location struct {
	Block Block `json:"block"`
	Start int   `json:"start"`
	End   int   `json:"end"`
}

type Resolution struct {
	State string `json:"state"`
	*Location
	Candidates []Location `json:"candidates,omitempty"`
}

func BuildAnchor(blocks []Block, target Target) (Anchor, error) {
	scope := blocks
	if target.BlockIndex != nil {
		index := *target.BlockIndex
		if index < 0 || index >= len(blocks) || (target.BlockID != "" && blocks[index].ID != target.BlockID) {
			return Anchor{}, ErrAnchorConflict
		}
		scope = blocks[index : index+1]
	} else if target.BlockID != "" {
		return Anchor{}, ErrInvalidAnchor
	}

	if target.Start != nil || target.End != nil {
		if target.BlockIndex == nil || target.Start == nil || target.End == nil || target.Exact != "" {
			return Anchor{}, ErrInvalidAnchor
		}
		return anchorFromRange(blocks, scope[0], *target.Start, *target.End, "text")
	}
	if target.Exact == "" {
		if target.BlockIndex == nil {
			return Anchor{}, ErrInvalidAnchor
		}
		return anchorFromRange(blocks, scope[0], 0, len([]rune(scope[0].Text)), "block")
	}

	exact := renderQuote(target.Exact)
	prefix, suffix := renderQuote(target.Prefix), renderQuote(target.Suffix)
	locations := quoteLocations(scope, exact, prefix, suffix)
	switch len(locations) {
	case 0:
		return Anchor{}, ErrInvalidAnchor
	case 1:
		location := locations[0]
		return anchorFromRange(blocks, location.Block, location.Start, location.End, "text")
	default:
		return Anchor{}, ErrAmbiguousAnchor
	}
}

func renderQuote(raw string) string {
	if raw != "" {
		if blocks := BuildBlocks(raw); len(blocks) == 1 {
			return blocks[0].Text
		}
	}
	return Normalize(raw)
}

func anchorFromRange(blocks []Block, block Block, start, end int, kind string) (Anchor, error) {
	characters := []rune(block.Text)
	if start < 0 || end <= start || end > len(characters) {
		return Anchor{}, ErrInvalidAnchor
	}
	const contextWidth = 48
	return Anchor{
		Block:              block,
		SectionFingerprint: duplicateSectionFingerprint(block, blocks),
		Selector: Selector{
			Kind:   kind,
			Exact:  string(characters[start:end]),
			Prefix: string(characters[max(0, start-contextWidth):start]),
			Suffix: string(characters[end:min(len(characters), end+contextWidth)]),
		},
	}, nil
}

func quoteLocations(blocks []Block, exact, prefix, suffix string) []Location {
	var matches []Location
	if exact == "" {
		return matches
	}
	target := []rune(exact)
	for _, block := range blocks {
		text := []rune(block.Text)
		for start := 0; start+len(target) <= len(text); start++ {
			end := start + len(target)
			if slices.Equal(text[start:end], target) &&
				strings.HasSuffix(strings.TrimRight(string(text[:start]), " "), strings.TrimRight(prefix, " ")) &&
				strings.HasPrefix(strings.TrimLeft(string(text[end:]), " "), strings.TrimLeft(suffix, " ")) {
				matches = append(matches, Location{Block: block, Start: start, End: end})
			}
		}
	}
	return matches
}

// Resolve derives a display location from the current final and preserves the saved anchor.
func Resolve(anchor Anchor, blocks []Block) Resolution {
	original := anchor.Block
	var matching, sameSection []Block
	for _, block := range blocks {
		if block.Type == original.Type && block.Text == original.Text {
			matching = append(matching, block)
			if sameHeadingPath(block.HeadingPath, original.HeadingPath) {
				sameSection = append(sameSection, block)
			}
		}
	}
	if len(sameSection) > 0 {
		matching = sameSection
	}
	if len(matching) > 1 && (anchor.SectionFingerprint == "" ||
		anchor.SectionFingerprint != duplicateSectionFingerprint(original, blocks)) {
		// An occurrence number can pass to a newly inserted duplicate. Use it
		// only when the section still matches the one explicitly anchored.
		return locateQuote(matching, anchor.Selector)
	}
	var identical []Block
	for _, block := range matching {
		if block.ID == original.ID {
			identical = append(identical, block)
		}
	}
	if len(identical) == 1 {
		if match := locateQuote(identical, anchor.Selector); match.State != "" {
			if match.Location != nil && match.Block.Index == original.Index && sameHeadingPath(match.Block.HeadingPath, original.HeadingPath) {
				match.State = "active"
			}
			return match
		}
	}

	if similar := mostSimilarBlock(original, blocks); similar != nil {
		if match := locateQuote([]Block{*similar}, anchor.Selector); match.State != "" {
			return match
		}
		return Resolution{State: "edited", Candidates: []Location{wholeBlock(*similar)}}
	}

	if match := locateQuote(blocks, anchor.Selector); match.State != "" {
		return match
	}

	var nearby []Location
	for _, block := range blocks {
		if block.Type == original.Type && block.Index >= original.Index-3 && block.Index <= original.Index+3 {
			nearby = append(nearby, wholeBlock(block))
		}
	}
	if len(nearby) > 0 {
		distance := func(index int) int { return max(index-original.Index, original.Index-index) }
		slices.SortStableFunc(nearby, func(a, b Location) int { return distance(a.Block.Index) - distance(b.Block.Index) })
		return Resolution{State: "edited", Candidates: nearby}
	}
	return Resolution{State: "lost"}
}

func duplicateSectionFingerprint(original Block, blocks []Block) string {
	var section []string
	copies := 0
	for _, block := range blocks {
		if sameHeadingPath(block.HeadingPath, original.HeadingPath) {
			section = append(section, block.ID)
			if block.Type == original.Type && block.Text == original.Text {
				copies++
			}
		}
	}
	if copies < 2 {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(section, "\n"))))
}

func wholeBlock(block Block) Location {
	return Location{Block: block, End: len([]rune(block.Text))}
}

func locateQuote(blocks []Block, selector Selector) Resolution {
	locations := quoteLocations(blocks, selector.Exact, "", "")
	if len(locations) > 1 && (selector.Prefix != "" || selector.Suffix != "") {
		if contextual := quoteLocations(blocks, selector.Exact, selector.Prefix, selector.Suffix); len(contextual) > 0 {
			locations = contextual
		}
	}
	switch len(locations) {
	case 0:
		return Resolution{}
	case 1:
		return Resolution{State: "moved", Location: &locations[0]}
	default:
		return Resolution{State: "ambiguous", Candidates: locations}
	}
}

func mostSimilarBlock(original Block, blocks []Block) *Block {
	const similarityThreshold = 0.60
	const margin = 0.15
	var best *Block
	var bestScore, secondScore float64
	for index := range blocks {
		block := &blocks[index]
		if block.Type != original.Type {
			continue
		}
		score := bigramDice(original.Text, block.Text)
		if sameHeadingPath(original.HeadingPath, block.HeadingPath) {
			score += margin
		}
		if score > bestScore {
			best, bestScore, secondScore = block, score, bestScore
		} else if score > secondScore {
			secondScore = score
		}
	}
	// A bonus and a margin of the same decimal value must compare equal.
	const epsilon = 1e-9
	if bestScore < similarityThreshold || bestScore-secondScore+epsilon < margin {
		return nil
	}
	return best
}

func bigramDice(a, b string) float64 {
	if a == b {
		return 1
	}
	left, right := []rune(a), []rune(b)
	if len(left) < 2 || len(right) < 2 {
		return 0
	}
	counts := map[[2]rune]int{}
	for index := 1; index < len(left); index++ {
		counts[[2]rune{left[index-1], left[index]}]++
	}
	shared := 0
	for index := 1; index < len(right); index++ {
		pair := [2]rune{right[index-1], right[index]}
		if counts[pair] > 0 {
			counts[pair]--
			shared++
		}
	}
	return 2 * float64(shared) / float64(len(left)+len(right)-2)
}
