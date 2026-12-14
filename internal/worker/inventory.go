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
	"strings"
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

func sameInventory(a, b inventory) bool {
	return a.Agent == b.Agent && slices.Equal(a.Skills, b.Skills) &&
		(a.Instructions == b.Instructions || a.Instructions != nil && b.Instructions != nil && *a.Instructions == *b.Instructions)
}

func blob(ctx context.Context, path string, buf []byte) (*string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
	for left := info.Size(); left > 0; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := io.ReadFull(f, buf[:min(left, int64(len(buf)))])
		if err != nil {
			return nil, err
		}
		_, _ = sum.Write(buf[:n])
		left -= int64(n)
	}
	return new(hex.EncodeToString(sum.Sum(nil))), nil
}

func observe(ctx context.Context, agents map[string]agent) ([]inventory, error) {
	result := make([]inventory, 0, len(agents))
	if len(agents) == 0 {
		return result, nil
	}
	buf := make([]byte, 32<<10)
	for _, id := range slices.Sorted(maps.Keys(agents)) {
		a := agents[id]
		hash, err := blob(ctx, a.Instructions, buf)
		if err != nil {
			return nil, err
		}
		item := inventory{Agent: id, Instructions: hash, Skills: []skill{}}
		if err := item.readSkills(ctx, a.Skills, buf); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, nil
}

func (item *inventory) readSkills(ctx context.Context, path string, buf []byte) error {
	dir, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := dir.ReadDir(128)
		if errors.Is(err, io.EOF) {
			slices.SortFunc(item.Skills, func(a, b skill) int { return strings.Compare(a.Name, b.Name) })
			return nil
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !entry.IsDir() && entry.Type()&(os.ModeSymlink|os.ModeIrregular) == 0 {
				continue
			}
			file := filepath.Join(path, entry.Name(), "SKILL.md")
			hash, err := blob(ctx, file, buf)
			if err != nil {
				return err
			}
			if hash != nil {
				item.Skills = append(item.Skills, skill{Name: entry.Name(), Hash: *hash})
				if len(item.Skills) > 2500 {
					return fmt.Errorf("more than 2500 skills for %s", item.Agent)
				}
			}
		}
	}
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
