package gitfetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"sort"
	"strings"
	"syscall"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

func advertisedCapabilities(adv *packp.AdvRefs) Capabilities {
	c := adv.Capabilities
	return Capabilities{
		Shallow:    c.Supports(capability.Shallow),
		DeepenNot:  c.Supports(capability.DeepenNot),
		Filter:     c.Supports(capability.Filter),
		WantByHash: c.Supports(capability.AllowReachableSHA1InWant) || c.Supports(capability.AllowTipSHA1InWant),
	}
}

func advertisedRefs(adv *packp.AdvRefs) []Ref {
	var refs []Ref
	for name, hash := range adv.References {
		ref := plumbing.ReferenceName(name)
		if !ref.IsBranch() && !ref.IsTag() {
			continue
		}
		if peeled, ok := adv.Peeled[name]; ok {
			hash = peeled
		}
		refs = append(refs, Ref{Name: name, Commit: hash.String()})
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })
	return refs
}

func resolveRef(refs []Ref, name string) (plumbing.Hash, error) {
	for _, ref := range refs {
		if ref.Name == name {
			return plumbing.NewHash(ref.Commit), nil
		}
	}
	return plumbing.ZeroHash, fmt.Errorf("%w: %s", ErrRefNotFound, name)
}

func (f *Fetcher) session(ctx context.Context, src Source) (transport.UploadPackSession, *packp.AdvRefs, error) {
	ep, err := transport.NewEndpoint(src.URL)
	if err != nil {
		return nil, nil, fetchError(src, nil, err)
	}
	var auth transport.AuthMethod
	if src.Token != "" {
		if ep.Protocol != "https" {
			return nil, nil, ErrInsecureAuth
		}
		auth = &githttp.BasicAuth{Username: "git", Password: src.Token}
	}
	remote, err := client.NewClient(ep)
	if err != nil {
		return nil, nil, fetchError(src, nil, err)
	}
	session, err := remote.NewUploadPackSession(ep, auth)
	if err != nil {
		return nil, nil, fetchError(src, nil, err)
	}
	ctx, e := Guard(ctx, src.URL, f.limits.StepBytes)
	ctx, cancel := context.WithTimeout(ctx, f.limits.StepTimeout)
	defer cancel()
	adv, err := session.AdvertisedReferencesContext(ctx)
	if err != nil {
		session.Close()
		return nil, nil, fetchError(src, e, err)
	}
	return session, adv, nil
}

func (f *Fetcher) fetchObjects(ctx context.Context, src Source, store *filesystem.Storage, wants []plumbing.Hash, depth packp.Depth, filter packp.Filter) (int64, error) {
	session, adv, err := f.session(ctx, src)
	if err != nil {
		return 0, err
	}
	defer session.Close()
	return f.upload(ctx, src, store, session, adv, wants, depth, filter)
}

// upload sends one upload-pack request and stores the pack it answers with. haves are commits the
// server is told the client has, so that nothing reachable from them is sent.
func (f *Fetcher) upload(ctx context.Context, src Source, store storage.Storer, session transport.UploadPackSession, adv *packp.AdvRefs, wants []plumbing.Hash, depth packp.Depth, filter packp.Filter, haves ...plumbing.Hash) (int64, error) {
	caps := advertisedCapabilities(adv)
	if !adv.Capabilities.Supports(capability.AllowReachableSHA1InWant) {
		tips := make(map[plumbing.Hash]bool)
		for _, hash := range adv.References {
			tips[hash] = true
		}
		for _, hash := range adv.Peeled {
			tips[hash] = true
		}
		for _, hash := range wants {
			if !tips[hash] {
				caps.WantByHash = false
			}
		}
	}
	if missing := caps.Missing(); len(missing) != 0 {
		return 0, fmt.Errorf("%w: %s", ErrUnsupported, strings.Join(missing, ", "))
	}
	req := packp.NewUploadPackRequestFromCapabilities(adv.Capabilities)
	req.Wants = wants
	req.Haves = haves
	if depth != nil {
		req.Depth = depth
		_ = req.Capabilities.Set(capability.Shallow)
		if _, ok := depth.(packp.DepthReference); ok {
			_ = req.Capabilities.Set(capability.DeepenNot)
		}
	}
	if filter != "" {
		req.Filter = filter
		_ = req.Capabilities.Set(capability.Filter)
	}
	req.Capabilities.Delete(capability.Sideband)
	req.Capabilities.Delete(capability.Sideband64k)
	ctx, e := Guard(ctx, src.URL, f.limits.StepBytes)
	ctx, cancel := context.WithTimeout(ctx, f.limits.StepTimeout)
	defer cancel()
	resp, err := session.UploadPack(ctx, req)
	if err != nil {
		return e.Received(), fetchError(src, e, err)
	}
	err = receivePack(store, resp)
	err = errors.Join(err, resp.Close())
	if err != nil {
		return e.Received(), fetchError(src, e, err)
	}
	shallow, err := store.Shallow()
	if err != nil {
		return e.Received(), err
	}
	merged := make(map[plumbing.Hash]bool, len(shallow)+len(resp.Shallows))
	for _, hash := range shallow {
		merged[hash] = true
	}
	for _, hash := range resp.Unshallows {
		delete(merged, hash)
	}
	for _, hash := range resp.Shallows {
		merged[hash] = true
	}
	shallow = shallow[:0]
	for hash := range merged {
		shallow = append(shallow, hash)
	}
	plumbing.HashesSort(shallow)
	return e.Received(), store.SetShallow(shallow)
}

// The transport bounds the response by StepBytes. go-git's filesystem writer
// leaves tmp_pack handles open on an indexing error. Parse the bounded bytes
// before opening that writer, including when a short transfer ends with EOF.
func receivePack(store storage.Storer, src io.Reader) error {
	if _, disk := store.(*filesystem.Storage); !disk {
		return packfile.UpdateObjectStorage(store, src)
	}
	pack, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	parser, err := packfile.NewParser(packfile.NewScanner(bytes.NewReader(pack)))
	if err != nil {
		return err
	}
	if _, err := parser.Parse(); err != nil {
		return err
	}
	return packfile.UpdateObjectStorage(store, bytes.NewReader(pack))
}

type redactedError struct {
	err   error
	token string
}

func (e *redactedError) Error() string { return strings.ReplaceAll(e.err.Error(), e.token, "***") }
func (e *redactedError) Unwrap() error { return e.err }

func fetchError(src Source, e *Egress, err error) error {
	if err == nil {
		return nil
	}
	var reason error
	var dns *net.DNSError
	var op *net.OpError
	var request *url.Error
	switch {
	case e != nil && e.Redirected():
		reason = ErrRedirected
	case e != nil && e.TooLarge():
		reason = ErrTooLarge
	case errors.Is(err, transport.ErrAuthenticationRequired), errors.Is(err, transport.ErrAuthorizationFailed):
		reason = ErrAuth
	case errors.Is(err, transport.ErrRepositoryNotFound):
		reason = ErrNotFound
	case e != nil && !e.responded.Load() &&
		(errors.As(err, &dns) || errors.As(err, &op) || errors.Is(err, syscall.ECONNREFUSED) ||
			errors.As(err, &request) && request.Timeout() || errors.Is(err, context.DeadlineExceeded)):
		reason = ErrUnreachable
	}
	if reason != nil && !errors.Is(err, reason) {
		err = fmt.Errorf("%w: %w", reason, err)
	}
	if src.Token != "" && strings.Contains(err.Error(), src.Token) {
		err = &redactedError{err: err, token: src.Token}
	}
	return err
}
