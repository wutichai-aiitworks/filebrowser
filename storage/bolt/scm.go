package bolt

import (
	"errors"

	"github.com/asdine/storm/v3"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/scm"
)

type scmRepoBackend struct{ db *storm.DB }

func (s scmRepoBackend) All() ([]*scm.Repo, error) {
	var v []*scm.Repo
	err := s.db.All(&v)
	if errors.Is(err, storm.ErrNotFound) {
		return []*scm.Repo{}, nil
	}
	return v, err
}

func (s scmRepoBackend) Get(id uint) (*scm.Repo, error) {
	var v scm.Repo
	err := s.db.One("ID", id, &v)
	if errors.Is(err, storm.ErrNotFound) {
		return nil, fberrors.ErrNotExist
	}
	return &v, err
}

func (s scmRepoBackend) Save(r *scm.Repo) error {
	err := s.db.Save(r)
	if errors.Is(err, storm.ErrAlreadyExists) {
		return fberrors.ErrExist
	}
	return err
}

func (s scmRepoBackend) Delete(id uint) error {
	err := s.db.DeleteStruct(&scm.Repo{ID: id})
	if errors.Is(err, storm.ErrNotFound) {
		return nil
	}
	return err
}

type scmTokenBackend struct{ db *storm.DB }

func (s scmTokenBackend) All() ([]*scm.Token, error) {
	var v []*scm.Token
	err := s.db.All(&v)
	if errors.Is(err, storm.ErrNotFound) {
		return []*scm.Token{}, nil
	}
	return v, err
}

func (s scmTokenBackend) Get(id uint) (*scm.Token, error) {
	var v scm.Token
	err := s.db.One("ID", id, &v)
	if errors.Is(err, storm.ErrNotFound) {
		return nil, fberrors.ErrNotExist
	}
	return &v, err
}

func (s scmTokenBackend) Save(t *scm.Token) error {
	err := s.db.Save(t)
	if errors.Is(err, storm.ErrAlreadyExists) {
		return fberrors.ErrExist
	}
	return err
}

func (s scmTokenBackend) Delete(id uint) error {
	err := s.db.DeleteStruct(&scm.Token{ID: id})
	if errors.Is(err, storm.ErrNotFound) {
		return nil
	}
	return err
}
