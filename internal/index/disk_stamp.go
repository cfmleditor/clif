package index

import (
	"io/fs"
	"strings"

	"go.lsp.dev/uri"
)

// DiskStamp is the size and time of a file when it was read for the index: a
// session joining an index others filled re-reads only the files whose stamp
// has moved. The zero stamp is a file whose version on disk is not known.
type DiskStamp struct {
	size    int64
	modTime int64
}

// StampOf is info's stamp. Taken before the file is read, so that a write
// between the two leaves the older stamp and the file is read again.
func StampOf(info fs.FileInfo) DiskStamp {
	return DiskStamp{size: info.Size(), modTime: info.ModTime().UnixNano()}
}

type diskStampEntry struct {
	stamp   DiskStamp
	fileURI uri.URI
}

// DiskStampOf is the stamp of the version of the file last read from disk. An
// editor's buffer indexed over it leaves it: the file has not changed.
func (idx *Index) DiskStampOf(fileURI uri.URI) DiskStamp {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	return idx.diskStamps[uriKey(fileURI)].stamp
}

// SetDiskStamp records the version of a file that was read for its includes
// alone; IndexParsedFile records an indexed one's.
func (idx *Index) SetDiskStamp(fileURI uri.URI, stamp DiskStamp) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	idx.setDiskStampLocked(strings.Clone(uriKey(fileURI)), uri.URI(strings.Clone(string(fileURI))), stamp)
}

func (idx *Index) setDiskStampLocked(key string, fileURI uri.URI, stamp DiskStamp) {
	if stamp == (DiskStamp{}) {
		return
	}

	if idx.diskStamps == nil {
		idx.diskStamps = make(map[string]diskStampEntry)
	}

	idx.diskStamps[key] = diskStampEntry{stamp: stamp, fileURI: fileURI}
}

// DiskStampFiles returns all URIs (both components and .cfm templates) that
// hold a recorded disk stamp in the index, preserving each file's original URI case.
func (idx *Index) DiskStampFiles() []uri.URI {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	out := make([]uri.URI, 0, len(idx.diskStamps))
	for k, e := range idx.diskStamps {
		if e.fileURI != "" {
			out = append(out, e.fileURI)
		} else if u, ok := idx.fileURIs[k]; ok {
			out = append(out, u)
		}
	}

	return out
}
