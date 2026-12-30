package services

import (
	"context"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/index"
)

// Zero selects the calling folder window. Only the main player coordinator
// can act on a queued request from a different window.
func (d *DriveService) shortcutBrowser(ctx context.Context, id uint) (viewerWindow, error) {
	if id == 0 {
		caller := callerWindow(ctx)
		if caller == nil {
			return viewerWindow{}, errShortcutInvalid
		}
		id = caller.ID()
	} else if d.menu == nil || !d.menu.mainCaller(ctx) {
		return viewerWindow{}, errShortcutInvalid
	}
	d.viewerMu.Lock()
	view, ok := d.viewerWindows[id]
	d.viewerMu.Unlock()
	if !ok || !view.state.Entry.Folder || view.expired() || d.byKey(view.account.key) != view.account || d.shortcutLocked() {
		return viewerWindow{}, errShortcutInvalid
	}
	return view, nil
}

// ShortcutChild checks ancestry and parent again when opening a file.
//
//wails:ignore
func (d *DriveService) ShortcutChild(ctx context.Context, windowID uint, parent, id string) (ShortcutTarget, error) {
	view, err := d.shortcutBrowser(ctx, windowID)
	if err != nil || !drive.ValidShareID(parent) {
		return ShortcutTarget{}, errShortcutInvalid
	}
	entry, err := d.liveShortcut(ctx, shortcutAccount(view.account), id, view.state.Entry.ID, nil)
	if err != nil {
		return ShortcutTarget{}, err
	}
	if entry.ParentID != parent || entry.Folder {
		return ShortcutTarget{}, i18n.New("文件已被移动或删除")
	}
	if _, err := d.shortcutBrowser(ctx, windowID); err != nil {
		return ShortcutTarget{}, err
	}
	return ShortcutTarget{Account: view.account.key, Entry: entry}, nil
}

// ShortcutChildren reads one live metadata page. A nested folder may have
// moved out of the shortcut since the previous visit, including on Back.
func (d *DriveService) ShortcutChildren(ctx context.Context, req ListRequest) (ListPage, error) {
	view, err := d.shortcutBrowser(ctx, 0)
	if err != nil || !drive.ValidShareID(req.ParentID) {
		return ListPage{}, errNoSuchFolder
	}
	parent, token := req.ParentID, req.PageToken
	c := lanCloud{drive: d}
	a, err := c.account(view.account.key)
	if err != nil || a.session != view.account {
		return ListPage{}, errNoSuchAccount
	}
	ctx, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	if parent != view.state.Entry.ID {
		entry, err := d.liveShortcut(ctx, a, parent, view.state.Entry.ID, nil)
		if err != nil {
			return ListPage{}, err
		}
		if !entry.Folder {
			return ListPage{}, errNoSuchFolder
		}
	}
	files, err := a.client.ListFiles(ctx, drive.ListFilesParams{
		ParentID: parent, PageToken: token, Filters: drive.OnlyLive(), Order: liveOrder(req),
		ThumbnailSize: drive.ThumbnailMedium,
	})
	if err != nil {
		return ListPage{}, d.classify(a.session, a.client, err)
	}
	if token != "" && files.NextPageToken == token {
		return ListPage{}, errNoSuchFolder
	}
	page := ListPage{Live: true, Total: -1, NextPageToken: files.NextPageToken, Entries: make([]Entry, 0, len(files.Files))}
	var folders []string
	for _, f := range files.Files {
		if shortcutChild(f, a.user, parent) {
			page.Entries = append(page.Entries, toEntry(f))
			if f.IsFolder() && f.ThumbnailLink == "" {
				folders = append(folders, f.ID)
			}
		}
	}
	if idx := view.account.index(); len(folders) > 0 && idx != nil && idx.syncer.Ready() {
		// Covers are optional: a failed index read must not hide the live listing.
		covers, _ := idx.store.FolderThumbnails(ctx, parent, folders)
		for i := range page.Entries {
			e := &page.Entries[i]
			if e.Folder && e.Thumbnail == "" {
				e.Thumbnail = covers[e.ID]
			}
		}
	}
	if c.current(a) != nil || view.expired() || d.shortcutLocked() || ctx.Err() != nil {
		return ListPage{}, context.Canceled
	}
	return page, nil
}

func shortcutChild(f drive.File, owner, parent string) bool {
	return f.ID != parent && f.ParentID == parent && liveCloudEntry(&f, owner) && shortcutAvailable(f)
}

// ShortcutPlaylist runs only after playback starts. A new account can play
// before its first index walk; in that case page just this folder, cancellably.
func (d *DriveService) ShortcutPlaylist(ctx context.Context, account, parent, category string) ([]index.PlaylistItem, error) {
	c := lanCloud{drive: d}
	a, err := c.account(account)
	if err != nil || d.shortcutLocked() {
		return nil, errNoSuchAccount
	}
	if parent != "" && !drive.ValidShareID(parent) || category != "audio" && category != "video" {
		return nil, errNoSuchFolder
	}
	var list []index.PlaylistItem
	if idx := a.session.index(); idx != nil && idx.syncer.Ready() {
		list, err = idx.store.Playlist(ctx, parent, category)
	} else {
		ctx, cancel := context.WithTimeout(ctx, driveTimeout)
		defer cancel()
		params := drive.ListFilesParams{ParentID: parent, Filters: drive.OnlyLive().Eq("kind", drive.KindFile)}
		seen := make(map[string]bool)
		for {
			files, e := a.client.ListFiles(ctx, params)
			if e != nil {
				return nil, d.classify(a.session, a.client, e)
			}
			if c.current(a) != nil || d.shortcutLocked() {
				return nil, context.Canceled
			}
			for _, f := range files.Files {
				if shortcutChild(f, a.user, parent) && categoryOf(f) == category {
					list = append(list, index.PlaylistItem{ID: f.ID, Name: f.Name, Size: int64(f.Size)})
				}
			}
			params.PageToken = files.NextPageToken
			if params.PageToken == "" {
				break
			}
			if seen[params.PageToken] {
				return nil, errNoSuchFolder
			}
			seen[params.PageToken] = true
		}
	}
	if c.current(a) != nil || d.shortcutLocked() {
		return nil, context.Canceled
	}
	return list, err
}

// PlayShortcut uses the actual PLAY response as the final identity check.
// Fallback means cloud progress was unknown, not that no record exists.
// The returned ID identifies this open in the player state stream.
func (d *DriveService) PlayShortcut(account, id, parent, category string, position, speed float64, fallback bool) (int64, error) {
	if account == "" || !drive.ValidShareID(id) || d.shortcutLocked() || category != "video" && category != "audio" {
		return 0, errShortcutInvalid
	}
	shortcut := shortcutPlay{parent: parent, category: category}
	_, err := d.play(account, id, max(position, 0), &speed, fallback, &shortcut)
	return shortcut.playID, err
}
