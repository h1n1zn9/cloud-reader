package library

import "time"

type ImageRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type Book struct {
	ID           string            `json:"id"`
	Title        string            `json:"title"`
	FolderPath   string            `json:"folderPath"` // e.g. "漫畫/WEBTOON" or "輕小說-MD/嗶哩輕小說"
	Type         string            `json:"type"`       // "manga" | "novel" | "audiobook"
	Format       string            `json:"format"`     // "cbz" | "folder" | "epub" | "txt" | "md" | "md-folder" | "audio-folder" | "audio"
	Source       string            `json:"source"`     // "gdrive" | "local"
	SourceID     string            `json:"sourceId"`   // Drive file/folder ID or local file path
	Size         int64             `json:"size"`
	ModifiedTime string            `json:"modifiedTime"`
	PageCount    int               `json:"pageCount,omitempty"`
	ImageFiles   []ImageRef        `json:"imageFiles,omitempty"`   // populated for format=="folder"
	ChapterFiles []ImageRef        `json:"chapterFiles,omitempty"` // populated for format=="md-folder"
	AudioFiles   []ImageRef        `json:"audioFiles,omitempty"`   // populated for format=="audio-folder"
	AssetFiles   map[string]string `json:"assetFiles,omitempty"`   // relative path (e.g. "images/img_001.jpg") -> DriveID or local path
}

type Progress struct {
	BookID           string             `json:"bookId"`
	Chapter          int                `json:"chapter"`                    // chapter index (novel) or 0 (manga)
	Page             int                `json:"page"`                       // page index (manga) or 0 (novel)
	Total            int                `json:"total"`                      // total pages or total chapters
	ScrollPct        float64            `json:"scrollPct"`                  // 0..1 scroll fraction inside chapter/webtoon
	ChapterPositions map[string]float64 `json:"chapterPositions,omitempty"` // per-chapter last position (scrollPct or page)
	AudioSec         float64            `json:"audioSec,omitempty"`
	AudioDuration    float64            `json:"audioDuration,omitempty"`
	UpdatedAt        time.Time          `json:"updatedAt"`
}

type LibraryIndex struct {
	ScannedAt time.Time `json:"scannedAt"`
	Books     []Book    `json:"books"`
}

type UserState struct {
	Progress map[string]Progress `json:"progress"`
}
