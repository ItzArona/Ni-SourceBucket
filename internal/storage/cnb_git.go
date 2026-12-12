package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage/memory"

	"ni-sourcebucket/internal/domain"
)

// CNB has no contents-write or tree/commit-write OpenAPI. Push one isolated
// orphan branch per UUID using smart HTTP; never clone or change the user's HEAD.
func (m *Manager) putCNBRepo(ctx context.Context, c domain.CNBConfig, key, filename string, source io.Reader, size int64) (domain.StoredObject, error) {
	data, err := readSource(ctx, source, size, contentsLimit)
	if err != nil {
		return domain.StoredObject{}, err
	}
	s := memory.NewStorage()
	blob := s.NewEncodedObject()
	blob.SetType(plumbing.BlobObject)
	blob.SetSize(size)
	writer, err := blob.Writer()
	if err != nil {
		return domain.StoredObject{}, errors.New("cannot prepare CNB Git blob")
	}
	_, err = writer.Write(data)
	closeErr := writer.Close()
	if err != nil || closeErr != nil {
		return domain.StoredObject{}, errors.New("cannot prepare CNB Git blob")
	}
	blobHash, err := s.SetEncodedObject(blob)
	if err != nil {
		return domain.StoredObject{}, errors.New("cannot store CNB Git blob")
	}
	tree := &object.Tree{Entries: []object.TreeEntry{{Name: filename, Mode: filemode.Regular, Hash: blobHash}}}
	treeObject := s.NewEncodedObject()
	if err := tree.Encode(treeObject); err != nil {
		return domain.StoredObject{}, errors.New("cannot prepare CNB Git tree")
	}
	treeHash, err := s.SetEncodedObject(treeObject)
	if err != nil {
		return domain.StoredObject{}, errors.New("cannot store CNB Git tree")
	}
	signature := object.Signature{Name: "SourceBucket", Email: "storage@sourcebucket.invalid", When: time.Now().UTC()}
	commit := &object.Commit{Author: signature, Committer: signature, TreeHash: treeHash, Message: "Store nsb object " + key + "\n"}
	commitObject := s.NewEncodedObject()
	if err := commit.Encode(commitObject); err != nil {
		return domain.StoredObject{}, errors.New("cannot prepare CNB Git commit")
	}
	commitHash, err := s.SetEncodedObject(commitObject)
	if err != nil {
		return domain.StoredObject{}, errors.New("cannot store CNB Git commit")
	}
	endpoint, err := transport.NewEndpoint(m.cnbGitURL + "/" + c.Repo + ".git")
	if err != nil {
		return domain.StoredObject{}, errors.New("invalid internal CNB Git endpoint")
	}
	requestCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	session, err := githttp.NewClient(m.httpClient()).NewReceivePackSession(endpoint, &githttp.BasicAuth{Username: "cnb", Password: c.Token})
	if err != nil {
		return domain.StoredObject{}, errors.New("cannot start CNB Git upload")
	}
	defer session.Close()
	refs, err := session.AdvertisedReferencesContext(requestCtx)
	if err != nil && !errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return domain.StoredObject{}, errors.New("CNB Git authentication or reference discovery failed")
	}
	branch := "nsb/" + key
	refName := plumbing.NewBranchReferenceName(branch)
	if refs != nil {
		if _, exists := refs.References[refName.String()]; exists {
			return domain.StoredObject{}, errors.New("CNB storage branch already exists; refusing to overwrite")
		}
	} else {
		refs = packp.NewAdvRefs()
	}
	var pack bytes.Buffer
	if _, err := packfile.NewEncoder(&pack, s, false).Encode([]plumbing.Hash{blobHash, treeHash, commitHash}, 0); err != nil {
		return domain.StoredObject{}, errors.New("cannot encode CNB Git upload")
	}
	request := packp.NewReferenceUpdateRequestFromCapabilities(refs.Capabilities)
	request.Commands = []*packp.Command{{Name: refName, Old: plumbing.ZeroHash, New: commitHash}}
	request.Packfile = io.NopCloser(bytes.NewReader(pack.Bytes()))
	report, err := session.ReceivePack(requestCtx, request)
	if err != nil || report != nil && report.Error() != nil {
		return domain.StoredObject{}, errors.New("CNB Git upload rejected")
	}
	return domain.StoredObject{Backend: "cnb_repo", Key: key, Repo: c.Repo, Branch: branch, Path: filename, SHA: commitHash.String(), Size: size}, nil
}
