package reportannotations

import (
	"errors"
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
	Block    Block    `json:"block"`
	Selector Selector `json:"selector"`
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
		return anchorFromRange(scope[0], *target.Start, *target.End, "text")
	}
	if target.Exact == "" {
		if target.BlockIndex == nil {
			return Anchor{}, ErrInvalidAnchor
		}
		return anchorFromRange(scope[0], 0, len([]rune(scope[0].Text)), "block")
	}

	exact := renderQuote(target.Exact)
	prefix, suffix := renderQuote(target.Prefix), renderQuote(target.Suffix)
	locations := quoteLocations(scope, exact, prefix, suffix)
	switch len(locations) {
	case 0:
		return Anchor{}, ErrInvalidAnchor
	case 1:
		location := locations[0]
		return anchorFromRange(location.Block, location.Start, location.End, "text")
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

func anchorFromRange(block Block, start, end int, kind string) (Anchor, error) {
	characters := []rune(block.Text)
	if start < 0 || end <= start || end > len(characters) {
		return Anchor{}, ErrInvalidAnchor
	}
	const contextWidth = 48
	return Anchor{
		Block: block,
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

// Resolve highlights a saved block identity in the current final. An
// unchanged block takes its original position, while unique moves keep their
// saved quote. Identical blocks in separate sections keep their heading path.
func Resolve(anchor Anchor, blocks []Block) Resolution {
	var matching, sameSection []Block
	for _, candidate := range blocks {
		if candidate.ID != anchor.Block.ID || candidate.Type != anchor.Block.Type || candidate.Text != anchor.Block.Text {
			continue
		}
		if sameHeadingPath(candidate.HeadingPath, anchor.Block.HeadingPath) {
			if candidate.Index == anchor.Block.Index {
				matching = []Block{candidate}
				sameSection = matching
				break
			}
			sameSection = append(sameSection, candidate)
		}
		matching = append(matching, candidate)
	}
	if len(sameSection) > 0 {
		matching = sameSection
	}
	selector := anchor.Selector
	locations := quoteLocations(matching, selector.Exact, selector.Prefix, selector.Suffix)
	switch len(locations) {
	case 0:
		return Resolution{State: "lost"}
	case 1:
		location := locations[0]
		state := "moved"
		if location.Block.Index == anchor.Block.Index && sameHeadingPath(location.Block.HeadingPath, anchor.Block.HeadingPath) {
			state = "active"
		}
		return Resolution{State: state, Location: &location}
	default:
		return Resolution{State: "ambiguous", Candidates: locations}
	}
}
