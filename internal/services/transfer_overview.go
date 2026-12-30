package services

import (
	"github.com/tonyflux/pkp/internal/download"
	"github.com/tonyflux/pkp/internal/upload"
)

// Only Transfer Center reads completed records. Keep paused, interrupted,
// cancelled and failed tasks for the overview, badges and removal warnings.
func (d *DriveService) IncompleteUploads() UploadSnapshot {
	return UploadSnapshot{Revision: upload.CurrentRevision(), Tasks: d.uploads(false)}
}

// DownloadSnapshot stamps the beginning of the read, like UploadSnapshot:
// an event from an earlier queue may race the read of a later queue.
type DownloadSnapshot struct {
	Revision uint64         `json:"revision"`
	Tasks    []DownloadTask `json:"tasks"`
}

func (d *DriveService) DownloadSnapshot() DownloadSnapshot {
	return DownloadSnapshot{Revision: download.CurrentRevision(), Tasks: d.Downloads()}
}

func (d *DriveService) IncompleteDownloads() DownloadSnapshot {
	return DownloadSnapshot{Revision: download.CurrentRevision(), Tasks: d.downloads(false)}
}
