package fbhttp

import (
	"errors"
	"path/filepath"
	"strings"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
)

// revokeShares deletes every public share that points at virtualPath or at
// anything below it, whichever user created it (GHSA-r6pg-pg54-rcr5,
// GHSA-m8v4-4w34-rrvf). A share stores its path relative to its owner's
// scope, and owners can have different scopes, so links are compared by the
// on-disk path they resolve to rather than by their stored path.
//
// Call it before the file is deleted, renamed or replaced: a link that
// survived would go on serving whatever later appears at that path.
func revokeShares(d *data, virtualPath string) error {
	links, err := d.store.Share.All()
	if errors.Is(err, fberrors.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	target := shareRealPath(d.server.Root, d.user.Scope, virtualPath)
	scopes := map[uint]string{d.user.ID: d.user.Scope}
	var errs error
	for _, link := range links {
		scope, ok := scopes[link.UserID]
		if !ok {
			owner, err := d.store.Users.Get(d.server.Root, d.server.FollowExternalSymlinks, link.UserID)
			if err != nil {
				// A share whose owner is gone cannot be served anyway.
				continue
			}
			scope = owner.Scope
			scopes[link.UserID] = scope
		}

		if pathWithin(shareRealPath(d.server.Root, scope, link.Path), target, d.server.CaseInsensitiveFs) {
			errs = errors.Join(errs, d.store.Share.Delete(link.Hash))
		}
	}
	return errs
}

func shareRealPath(root, scope, virtualPath string) string {
	return filepath.Join(root, filepath.Join("/", scope), filepath.FromSlash(slashClean(virtualPath)))
}

// pathWithin reports whether p is dir or lies below it.
func pathWithin(p, dir string, caseInsensitive bool) bool {
	if caseInsensitive {
		p, dir = strings.ToLower(p), strings.ToLower(dir)
	}
	if p == dir {
		return true
	}
	return strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// revokeReplaced revokes the links to dst when an operation is about to
// replace something that already exists there.
func revokeReplaced(d *data, dst string) error {
	if _, err := d.user.Fs.Stat(dst); err != nil {
		return nil
	}
	return revokeShares(d, dst)
}
