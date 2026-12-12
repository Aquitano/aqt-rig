package worker

import (
	"context"
	"crypto/sha1" //nolint:gosec // Git blob IDs in the hub's catalog use SHA-1.
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

type inventory struct {
	Agent        string  `json:"agent"`
	Instructions *string `json:"instructions"`
	Skills       []skill `json:"skills"`
}

type skill struct {
	Name string `json:"name"`
	Hash string `json:"hash"`
}

func blob(path string) (*string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	sum := sha1.New() //nolint:gosec // Match git hash-object.
	fmt.Fprintf(sum, "blob %d\x00", info.Size())
	if _, err := io.Copy(sum, f); err != nil {
		return nil, err
	}
	return new(hex.EncodeToString(sum.Sum(nil))), nil
}

func observe(ctx context.Context, agents map[string]agent) ([]inventory, error) {
	result := make([]inventory, 0, len(agents))
	for _, id := range slices.Sorted(maps.Keys(agents)) {
		a := agents[id]
		hash, err := blob(a.Instructions)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(a.Skills)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		item := inventory{Agent: id, Instructions: hash, Skills: []skill{}}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !entry.IsDir() && entry.Type()&(os.ModeSymlink|os.ModeIrregular) == 0 {
				continue
			}
			file := filepath.Join(a.Skills, entry.Name(), "SKILL.md")
			hash, err := blob(file)
			if err != nil {
				return nil, err
			}
			if hash != nil {
				item.Skills = append(item.Skills, skill{Name: entry.Name(), Hash: *hash})
			}
		}
		if len(item.Skills) > 2500 {
			return nil, fmt.Errorf("more than 2500 skills for %s", id)
		}
		result = append(result, item)
	}
	return result, nil
}

func (h *heartbeat) scan(ctx context.Context, cfg settings) {
	h.Offers, h.ConfigHead = []offer{}, nil
	if cfg.ConfigRepo != "" {
		if head, err := git(ctx, cfg.ConfigRepo, "rev-parse", "--verify", "HEAD"); err == nil && commitID.MatchString(head) {
			h.ConfigHead = &head
		}
	}
	for _, id := range slices.Sorted(maps.Keys(cfg.Projects)) {
		p := cfg.Projects[id]
		head, err := git(ctx, p.Repo, "rev-parse", "--verify", "HEAD")
		if err != nil || !commitID.MatchString(head) {
			log.Printf("skip project %s: no readable HEAD", id)
			continue
		}
		for _, task := range slices.Sorted(maps.Keys(p.Jobs)) {
			h.Offers = append(h.Offers, offer{Project: id, Task: task, Head: head, Fetch: p.Fetch, Timeout: p.Jobs[task].seconds()})
		}
	}
	items, err := observe(ctx, cfg.Agents)
	if err != nil {
		log.Print(err)
		h.InventoryError = "Could not read agent files. Check the worker log and directory permissions."
		h.Inventory = nil
		return
	}
	h.Inventory, h.InventoryError = &items, ""
}
