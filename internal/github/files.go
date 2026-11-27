package github

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/akshaysangma/lgtme/internal/diff"
)

const (
	filesPerPage = 100
	maxPRFiles   = 3000 // GitHub's limit for this endpoint
)

type restFile struct {
	Filename         string  `json:"filename"`
	PreviousFilename string  `json:"previous_filename"`
	Status           string  `json:"status"`
	Additions        int     `json:"additions"`
	Deletions        int     `json:"deletions"`
	Patch            *string `json:"patch"`
}

// PRFiles lists a PR's changed files with their parsed patches, from REST
// `GET /repos/{o}/{r}/pulls/{n}/files` (all pages, at most 3000 files).
//
// A file without a patch is Binary when it has no added or deleted lines
// (and isn't a pure rename or mode change); otherwise GitHub left the patch
// out because it is too large, and the file is TooLarge.
func (c *Client) PRFiles(ctx context.Context, ref PRRef) ([]diff.File, error) {
	var files []diff.File
	for page := 1; len(files) < maxPRFiles; page++ {
		var batch []restFile
		path := fmt.Sprintf("/repos/%s/%s/pulls/%d/files?per_page=%d&page=%d",
			url.PathEscape(ref.Owner), url.PathEscape(ref.Repo), ref.Number, filesPerPage, page)
		if err := c.do(ctx, "GET", path, nil, &batch, true); err != nil {
			return nil, err
		}
		for _, rf := range batch {
			f, err := toDiffFile(rf)
			if err != nil {
				return nil, err
			}
			files = append(files, f)
		}
		if len(batch) < filesPerPage {
			break
		}
	}
	if len(files) > maxPRFiles {
		files = files[:maxPRFiles]
	}
	return files, nil
}

func toDiffFile(rf restFile) (diff.File, error) {
	f := diff.File{
		Path:      rf.Filename,
		PrevPath:  rf.PreviousFilename,
		Status:    rf.Status,
		Additions: rf.Additions,
		Deletions: rf.Deletions,
		Hunks:     []diff.Hunk{},
	}
	switch {
	case rf.Patch != nil && strings.HasPrefix(*rf.Patch, "Binary files "):
		f.Binary = true
	case rf.Patch != nil:
		hunks, err := diff.ParsePatch(*rf.Patch)
		if err != nil {
			// One odd patch mustn't block the whole PR: show the file as
			// unrenderable (the agent can still read it from the checkout).
			f.TooLarge, f.ParseError = true, err.Error()
			break
		}
		if hunks != nil {
			f.Hunks = hunks
		}
	case rf.Additions == 0 && rf.Deletions == 0:
		// Pure renames, copies and mode changes have no patch and no lines either.
		f.Binary = rf.Status != "renamed" && rf.Status != "copied" && rf.Status != "changed"
	default:
		f.TooLarge = true
	}
	return f, nil
}
