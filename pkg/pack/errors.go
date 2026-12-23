package pack

import "errors"

var (
	errLinkOutside = errors.New("symlink leads out of the packed folder")
	errLinkHidden  = errors.New("symlink leads to a hidden file, which is never packed")
)
