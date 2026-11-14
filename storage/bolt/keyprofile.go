package bolt

import (
	"errors"

	"github.com/asdine/storm/v3"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/remote"
)

type keyProfileBackend struct {
	db *storm.DB
}

func (s keyProfileBackend) All() ([]*remote.KeyProfile, error) {
	var v []*remote.KeyProfile
	err := s.db.All(&v)
	if errors.Is(err, storm.ErrNotFound) {
		return []*remote.KeyProfile{}, nil
	}
	return v, err
}

func (s keyProfileBackend) Get(id uint) (*remote.KeyProfile, error) {
	var v remote.KeyProfile
	err := s.db.One("ID", id, &v)
	if errors.Is(err, storm.ErrNotFound) {
		return nil, fberrors.ErrNotExist
	}
	return &v, err
}

func (s keyProfileBackend) Save(p *remote.KeyProfile) error {
	err := s.db.Save(p)
	if errors.Is(err, storm.ErrAlreadyExists) {
		return fberrors.ErrExist
	}
	return err
}

func (s keyProfileBackend) Delete(id uint) error {
	err := s.db.DeleteStruct(&remote.KeyProfile{ID: id})
	if errors.Is(err, storm.ErrNotFound) {
		return nil
	}
	return err
}
