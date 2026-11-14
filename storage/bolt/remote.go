package bolt

import (
	"errors"

	"github.com/asdine/storm/v3"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/remote"
)

type remoteBackend struct {
	db *storm.DB
}

func (s remoteBackend) All() ([]*remote.Target, error) {
	var v []*remote.Target
	err := s.db.All(&v)
	if errors.Is(err, storm.ErrNotFound) {
		return []*remote.Target{}, nil
	}
	return v, err
}

func (s remoteBackend) Get(id uint) (*remote.Target, error) {
	var v remote.Target
	err := s.db.One("ID", id, &v)
	if errors.Is(err, storm.ErrNotFound) {
		return nil, fberrors.ErrNotExist
	}
	return &v, err
}

func (s remoteBackend) Save(t *remote.Target) error {
	err := s.db.Save(t)
	if errors.Is(err, storm.ErrAlreadyExists) {
		return fberrors.ErrExist
	}
	return err
}

func (s remoteBackend) Delete(id uint) error {
	err := s.db.DeleteStruct(&remote.Target{ID: id})
	if errors.Is(err, storm.ErrNotFound) {
		return nil
	}
	return err
}
