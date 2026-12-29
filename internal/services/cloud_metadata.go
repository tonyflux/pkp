package services

import (
	"context"
	"errors"
	"net/http"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/syncfs"
)

const maxCloudDepth = 512

var errCloudMetadata = errors.New("invalid_cloud_metadata")

func liveCloudEntry(f *drive.File, owner string) bool {
	return !f.Trashed && f.DeleteTime == "" && (f.UserID == "" || f.UserID == owner)
}

func knownCloudEntry(f *drive.File) bool {
	return drive.ValidShareID(f.ID) && (f.ParentID == "" || drive.ValidShareID(f.ParentID)) &&
		f.Name != "" && (f.Kind == drive.KindFile || f.IsFolder())
}

func privateCloudFolder(f *drive.File) bool {
	return f.ParentID == "" && f.IsFolder() && syncfs.IsCredentialDir(f.Name)
}

// GetFile and batchGet can return 500 for accessible folders. Only that
// response permits an exact, single-page lookup; never scan the drive.
func cloudMetadata500(err error) bool {
	var api *drive.APIError
	return errors.As(err, &api) && api.Status == http.StatusInternalServerError
}

func exactCloudEntry(ctx context.Context, client *drive.Client, owner, id string, size drive.ThumbnailSize) (*drive.File, error) {
	if !drive.ValidShareID(id) {
		return nil, errCloudMetadata
	}
	page, err := client.ListFiles(ctx, drive.ListFilesParams{
		ParentID: drive.WholeTree, Filters: drive.OnlyLive().Eq("id", id), Limit: 1, ThumbnailSize: size,
	})
	if err != nil {
		return nil, err
	}
	if len(page.Files) != 1 || page.NextPageToken != "" {
		return nil, errCloudMetadata
	}
	f := &page.Files[0]
	if f.ID != id || !liveCloudEntry(f, owner) || !knownCloudEntry(f) {
		return nil, errCloudMetadata
	}
	return f, nil
}

func cloudMetadata(ctx context.Context, client *drive.Client, owner, id string, size drive.ThumbnailSize) (*drive.File, error) {
	if !drive.ValidShareID(id) {
		return nil, errCloudMetadata
	}
	f, err := client.GetFile(ctx, id, drive.GetFileParams{ThumbnailSize: size})
	if err != nil {
		if !cloudMetadata500(err) {
			return nil, err
		}
		f, err = exactCloudEntry(ctx, client, owner, id, size)
		if err != nil {
			return nil, err
		}
		if !f.IsFolder() {
			return nil, errCloudMetadata
		}
		return f, nil
	}
	if f.ID != id || !liveCloudEntry(f, owner) || !knownCloudEntry(f) {
		return nil, errCloudMetadata
	}
	return f, nil
}

// A path hint is optional. Only stale evidence or an unsupported batch
// endpoint permits walking the live chain one ID at a time.
func retryCloudPath(err error) bool {
	var api *drive.APIError
	return errors.Is(err, errCloudMetadata) || errors.As(err, &api) &&
		(api.Status == http.StatusNotFound || api.Status == http.StatusMethodNotAllowed && api.Path == "/drive/v1/files:batchGet")
}

// Each chunk is independently exact: a duplicate, omission or unrelated
// entry cannot stand in for a requested ID, even across sharing chunks.
func batchCloudMetadata(ctx context.Context, client *drive.Client, owner string, ids []string, size drive.ThumbnailSize) (map[string]*drive.File, error) {
	if len(ids) > drive.MaxListLimit {
		return nil, errCloudMetadata
	}
	byID := make(map[string]*drive.File, len(ids))
	for _, id := range ids {
		if _, duplicate := byID[id]; duplicate || !drive.ValidShareID(id) {
			return nil, errCloudMetadata
		}
		byID[id] = nil
	}
	files, err := client.BatchGetFiles(ctx, ids, drive.GetFileParams{ThumbnailSize: size})
	if err != nil {
		if !cloudMetadata500(err) {
			return nil, err
		}
		for _, id := range ids {
			f, err := exactCloudEntry(ctx, client, owner, id, size)
			if err != nil {
				return nil, err
			}
			byID[id] = f
		}
		return byID, nil
	}
	if len(files) != len(ids) {
		return nil, errCloudMetadata
	}
	for i := range files {
		f := &files[i]
		if old, requested := byID[f.ID]; !requested || old != nil || !liveCloudEntry(f, owner) || !knownCloudEntry(f) {
			return nil, errCloudMetadata
		}
		byID[f.ID] = f
	}
	return byID, nil
}
