package registry_test

import (
	"github.com/ownlabs-dev/ablage"
	"github.com/ownlabs-dev/ablage/memstore"
)

func memstoreNew() ablage.Store { return memstore.New() }
