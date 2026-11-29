package agents

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"time"

	"github.com/filebrowser/filebrowser/v2/agents/hubpb"
)

// P3: writes to an agent's "rw" roots, through fbhub. There is no delete.
// The agent's local policy decides which roots are writable, whether chmod
// is allowed and the per-file size cap; fbhub and this client only check
// what they can before the data moves.

// putAnswerTimeout bounds the wait for an upload's answer after the
// trailer: fbhub waits up to 2 min for the agent's fsync and rename.
const putAnswerTimeout = 3 * time.Minute

// ErrTooLarge reports an upload over the limit (the caller's, or the
// root's max_file_bytes).
var ErrTooLarge = errors.New("agents: the file exceeds the size limit")

func (c *Client) writeAnswer(i *hubpb.FileInfo, p string) (*FileInfo, error) {
	fi, ok := fileInfo(i)
	if !ok || fi.Name != BaseName(p) {
		return nil, errBadAnswer
	}
	return &fi, nil
}

// Put streams r to p on the agent. limit > 0 caps the size (the root's
// max_file_bytes applies regardless); replace allows overwriting an
// existing file, which is otherwise KindExists. A non-zero mtime is set on
// the new file. The upload is atomic: on any error nothing is left behind.
func (c *Client) Put(ctx context.Context, agentID, p string, r io.Reader, limit int64, replace bool, mtime time.Time) (*FileInfo, error) {
	if limit < 0 {
		limit = 0
	}
	ctx, cancel := context.WithCancel(outgoing(ctx))
	defer cancel()
	st, err := c.hub.Put(ctx)
	if err != nil {
		return nil, classify(err)
	}
	var ms int64
	if !mtime.IsZero() {
		ms = mtime.UnixMilli()
	}
	header := &hubpb.PutFileMsg{Part: &hubpb.PutFileMsg_Header{Header: &hubpb.PutFileHeader{
		AgentId: agentID, Path: p, Replace: replace, Limit: uint64(limit), MtimeUnixMs: ms,
	}}}
	if err := st.Send(header); err != nil {
		return nil, c.putFailed(st, err)
	}
	sum := sha256.New()
	sent, err := sendBody(st, r, limit, sum)
	if errors.Is(err, errSend) {
		return nil, c.putFailed(st, err)
	}
	if err != nil {
		return nil, err // cancel() drops the stream: nothing is kept
	}
	trailer := &hubpb.PutFileMsg{Part: &hubpb.PutFileMsg_Trailer{Trailer: &hubpb.PutFileTrailer{
		Bytes: uint64(sent), Sha256: sum.Sum(nil),
	}}}
	if err := st.Send(trailer); err != nil {
		return nil, c.putFailed(st, err)
	}
	done := make(chan struct{})
	var info *hubpb.FileInfo
	go func() {
		info, err = st.CloseAndRecv()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(putAnswerTimeout):
		cancel()
		<-done
	}
	if err != nil {
		return nil, classify(err)
	}
	return c.writeAnswer(info, p)
}

// errSend marks a failed send to fbhub (its own reason follows).
var errSend = errors.New("agents: upload stream closed")

// sendBody streams r in chunks, hashing as it goes. A source error or the
// limit abandons the upload; a send error wraps errSend.
func sendBody(st interface {
	Send(*hubpb.PutFileMsg) error
}, r io.Reader, limit int64, sum hash.Hash) (int64, error) {
	buf := make([]byte, maxChunk)
	var sent int64
	for {
		n, rerr := io.ReadFull(r, buf)
		if n > 0 {
			sent += int64(n)
			if limit > 0 && sent > limit {
				return sent, ErrTooLarge
			}
			sum.Write(buf[:n])
			msg := &hubpb.PutFileMsg{Part: &hubpb.PutFileMsg_Data{Data: append([]byte(nil), buf[:n]...)}}
			if err := st.Send(msg); err != nil {
				return sent, fmt.Errorf("%w: %w", errSend, err)
			}
		}
		if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
			return sent, nil
		}
		if rerr != nil {
			return sent, rerr
		}
	}
}

// putFailed turns a failed send into the hub's own reason when it has one.
func (c *Client) putFailed(st interface {
	CloseAndRecv() (*hubpb.FileInfo, error)
}, sendErr error) error {
	if _, err := st.CloseAndRecv(); err != nil {
		return classify(err)
	}
	return classify(sendErr)
}

// CreateExcl creates an empty file; KindExists if p exists.
func (c *Client) CreateExcl(ctx context.Context, agentID, p string) (*FileInfo, error) {
	ctx, cancel := bounded(outgoing(ctx), fileTimeout)
	defer cancel()
	i, err := c.hub.CreateExcl(ctx, &hubpb.FileRequest{AgentId: agentID, Path: p})
	if err != nil {
		return nil, classify(err)
	}
	return c.writeAnswer(i, p)
}

// MkdirAll creates p and any missing parents.
func (c *Client) MkdirAll(ctx context.Context, agentID, p string) (*FileInfo, error) {
	ctx, cancel := bounded(outgoing(ctx), fileTimeout)
	defer cancel()
	i, err := c.hub.MkdirAll(ctx, &hubpb.FileRequest{AgentId: agentID, Path: p})
	if err != nil {
		return nil, classify(err)
	}
	return c.writeAnswer(i, p)
}

// Rename moves from to within one root. Without replace an existing
// target is KindExists; with it, only a file is replaced.
func (c *Client) Rename(ctx context.Context, agentID, from, to string, replace bool) (*FileInfo, error) {
	ctx, cancel := bounded(outgoing(ctx), fileTimeout)
	defer cancel()
	i, err := c.hub.Rename(ctx, &hubpb.RenameFileRequest{AgentId: agentID, From: from, To: to, Replace: replace})
	if err != nil {
		return nil, classify(err)
	}
	return c.writeAnswer(i, to)
}

// Chmod sets permission bits 0-0777 on roots that allow it.
func (c *Client) Chmod(ctx context.Context, agentID, p string, mode uint32) (*FileInfo, error) {
	if mode > 0o777 {
		return nil, &Error{Kind: KindInvalid, Msg: "mode must be 0-0777"}
	}
	ctx, cancel := bounded(outgoing(ctx), fileTimeout)
	defer cancel()
	i, err := c.hub.Chmod(ctx, &hubpb.ChmodFileRequest{AgentId: agentID, Path: p, Mode: mode})
	if err != nil {
		return nil, classify(err)
	}
	return c.writeAnswer(i, p)
}
