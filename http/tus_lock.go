package fbhttp

import "sync"

// uploadLocks serializes PATCH requests per upload (GHSA-4r8p-gqj2-mwgm).
// Without it, two concurrent chunks for the same offset both pass the
// "file size == Upload-Offset" check and both append, writing past the
// declared Upload-Length, and one chunk's rollback can truncate the other's
// data. The lock spans the size check through the write.
//
// It is in-process only, which matches the deployment: the Bolt database
// holds an exclusive lock, so filebrowser runs as a single instance.
var uploadLocks = &keyedLocks{held: map[string]struct{}{}}

type keyedLocks struct {
	mu   sync.Mutex
	held map[string]struct{}
}

// tryLock takes the lock for key without waiting. It reports false when
// another request holds it; the caller answers 409 and the tus client retries
// once the other chunk is done, instead of queueing behind a long transfer.
func (k *keyedLocks) tryLock(key string) (unlock func(), ok bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, busy := k.held[key]; busy {
		return nil, false
	}
	k.held[key] = struct{}{}
	return func() {
		k.mu.Lock()
		delete(k.held, key)
		k.mu.Unlock()
	}, true
}
