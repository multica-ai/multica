// Package ee links the commercial server features into the binary. Each
// subpackage registers itself with package extension from init.
package ee

import (
	_ "github.com/multica-ai/multica/server/ee/projectfolder"
)
