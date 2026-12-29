package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"cloud-reader/internal/config"
	"cloud-reader/internal/gdrive"
)

var volumeRe = regexp.MustCompile(`(?i)_(?:第\d+(?:\.\d+)?[卷冊集](?:-after)?|番外|外傳|短篇集)(?:_p?\d+)*$`)
var chunkRe = regexp.MustCompile(`(?i)^(.*?)_ch(\d+)-(\d+)$`)

type driveItem struct {
	ID       string
	Name     string
	MimeType string
	ParentID string
	RelPath  string // e.g. "輕小說-EPUB/嗶哩輕小說（繁體）"
}

type movePlan struct {
	FileID      string
	OldParentID string
	OldPath     string
	OldName     string
	TargetPath  string // e.g. "輕小說-EPUB/嗶哩輕小說（繁體）/女主角們都想殺掉我"
	NewName     string
	Conflict    bool
}

func main() {
	apply := flag.Bool("apply", false, "actually move/rename files in Google Drive (default is dry-run)")
	flag.Parse()

	cfg := config.Load()
	if cfg.GDriveFolderID == "" {
		log.Fatalf("GDRIVE_FOLDER_ID not set")
	}
	tp, err := gdrive.NewTokenProviderFromFile(cfg.ServiceAccountFile, nil)
	if err != nil {
		log.Fatalf("load service account: %v", err)
	}
	tp.SetScope("https://www.googleapis.com/auth/drive")
	client := gdrive.NewClient(tp)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	var files []driveItem
	folderCache := map[string]string{"": cfg.GDriveFolderID}

	var walk func(folderID, rel string, depth int) error
	walk = func(folderID, rel string, depth int) error {
		if depth > 8 {
			return nil
		}
		kids, err := client.ListChildren(ctx, folderID)
		if err != nil {
			return err
		}
		for _, k := range kids {
			if strings.HasPrefix(k.Name, ".") || k.Name == "_Backup" {
				continue
			}
			if k.MimeType == gdrive.FolderMimeType {
				subRel := k.Name
				if rel != "" {
					subRel = rel + "/" + k.Name
				}
				folderCache[subRel] = k.ID
				if err := walk(k.ID, subRel, depth+1); err != nil {
					return err
				}
				continue
			}
			files = append(files, driveItem{
				ID:       k.ID,
				Name:     k.Name,
				MimeType: k.MimeType,
				ParentID: folderID,
				RelPath:  rel,
			})
		}
		return nil
	}

	if err := walk(cfg.GDriveFolderID, "", 0); err != nil {
		log.Fatalf("scan drive: %v", err)
	}

	fmt.Printf("Scanned %d files across Google Drive root.\n", len(files))
	plans := planMoves(files)
	if len(plans) == 0 {
		fmt.Println("All novel files in Google Drive are already cleanly organized!")
		return
	}

	fmt.Printf("Found %d novel file(s) to organize:\n", len(plans))
	for i, p := range plans {
		if p.Conflict {
			fmt.Print("CONFLICT (skipped) ")
		}
		fmt.Printf("  %2d. [%s/%s]  ->  [%s/%s]\n", i+1, p.OldPath, p.OldName, p.TargetPath, p.NewName)
	}

	if !*apply {
		fmt.Println("\nDry-run only. Pass --apply to execute these moves.")
		return
	}

	ensureFolder := func(relPath string) (string, error) {
		if id, ok := folderCache[relPath]; ok {
			return id, nil
		}
		parts := splitNonEmpty(relPath)
		curRel := ""
		curID := cfg.GDriveFolderID
		for _, part := range parts {
			nextRel := part
			if curRel != "" {
				nextRel = curRel + "/" + part
			}
			if id, ok := folderCache[nextRel]; ok {
				curID = id
				curRel = nextRel
				continue
			}
			// Double check if folder exists on Drive
			kids, err := client.ListChildren(ctx, curID)
			if err != nil {
				return "", err
			}
			found := ""
			for _, k := range kids {
				if k.MimeType == gdrive.FolderMimeType && k.Name == part {
					found = k.ID
					break
				}
			}
			if found == "" {
				found, err = client.CreateFolder(ctx, curID, part)
				if err != nil {
					return "", err
				}
				fmt.Printf("  + Created folder: %s\n", nextRel)
			}
			folderCache[nextRel] = found
			curID = found
			curRel = nextRel
		}
		return curID, nil
	}

	okCnt := 0
	for _, p := range plans {
		if p.Conflict {
			continue
		}
		dstID, err := ensureFolder(p.TargetPath)
		if err != nil {
			fmt.Printf("  ! Failed folder %s: %v\n", p.TargetPath, err)
			continue
		}
		renameTo := ""
		if p.NewName != p.OldName {
			renameTo = p.NewName
		}
		if err := client.MoveAndRenameFile(ctx, p.FileID, p.OldParentID, dstID, renameTo); err != nil {
			fmt.Printf("  ! Failed move %s: %v\n", p.OldName, err)
			continue
		}
		okCnt++
		fmt.Printf("  ✓ Moved: %s/%s\n", p.TargetPath, p.NewName)
	}
	fmt.Printf("\nDone! Organized %d / %d novel files in Google Drive.\n", okCnt, len(plans))
}

func splitNonEmpty(p string) []string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

var invalidTitle = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)

func cleanTitle(name string) string {
	name = strings.Trim(invalidTitle.ReplaceAllString(name, "_"), " .")
	if name == "" {
		return "_"
	}
	return name
}

func planMoves(files []driveItem) []movePlan {
	targets := map[string]int{}
	occupied := map[string]string{}
	for _, f := range files {
		occupied[strings.ToLower(f.RelPath+"/"+f.Name)] = f.ID
	}
	var plans []movePlan

	for _, f := range files {
		ext := strings.ToLower(path.Ext(f.Name))
		if ext != ".epub" && ext != ".md" && ext != ".txt" {
			continue
		}
		segs := splitNonEmpty(f.RelPath)
		// Skip already-organized chapter-folder MD files (e.g. 輕小說-MD/<來源>/<書名>/001_xxx.md)
		if ext == ".md" && len(segs) >= 3 && segs[0] == "輕小說-MD" {
			continue
		}

		rootBucket := "輕小說-" + strings.ToUpper(ext[1:])

		// Determine source folder name
		sourceName := "未分類來源"
		if len(segs) >= 2 && (segs[0] == "輕小說-EPUB" || segs[0] == "輕小說-MD" || segs[0] == "輕小說-TXT" || segs[0] == "輕小說") {
			sourceName = segs[1]
		} else if len(segs) == 1 && segs[0] != "輕小說-EPUB" && segs[0] != "輕小說-MD" && segs[0] != "輕小說-TXT" && segs[0] != "輕小說" {
			sourceName = segs[0]
		}

		stem := strings.TrimSuffix(f.Name, path.Ext(f.Name))
		bookName := cleanTitle(stem)
		newName := bookName + path.Ext(f.Name)
		if m := chunkRe.FindStringSubmatch(stem); len(m) == 4 {
			bookName = cleanTitle(m[1])
			a, _ := strconv.Atoi(m[2])
			b, _ := strconv.Atoi(m[3])
			newName = fmt.Sprintf("%s_ch%03d-%03d%s", bookName, a, b, ext)
		}

		if ext == ".epub" {
			base := bookName
			if chunkRe.MatchString(stem) {
				base = strings.TrimSuffix(base, "_inc")
			}
			if title := volumeRe.ReplaceAllString(base, ""); title != "" {
				bookName = title
			}
		}
		targetRel := rootBucket + "/" + sourceName + "/" + bookName
		targets[strings.ToLower(targetRel+"/"+newName)]++
		plans = append(plans, movePlan{
			FileID:      f.ID,
			OldParentID: f.ParentID,
			OldPath:     f.RelPath,
			OldName:     f.Name,
			TargetPath:  targetRel,
			NewName:     newName,
		})
	}

	out := plans[:0]
	for _, p := range plans {
		key := strings.ToLower(p.TargetPath + "/" + p.NewName)
		id, exists := occupied[key]
		p.Conflict = targets[key] > 1 || (exists && id != p.FileID)
		if p.Conflict || p.TargetPath != p.OldPath || p.NewName != p.OldName {
			out = append(out, p)
		}
	}
	return out
}
