# go-dlm

A Go client for [dlm](https://github.com/oleg-jukovec/dlm) — the
cluster-wide lock manager for Tarantool 3, a distributed lock manager
packaged as an application role.

The module is in bootstrap: it builds, imports and tests from a clean
checkout, and its public surface is currently a single placeholder
call. The lock client API is under development.

## Requirements

- Go 1.26 or newer. Any newer toolchain builds the module unchanged.

## Install

```
go get github.com/oleg-jukovec/go-dlm
```

## Usage

```go
package main

import (
	"fmt"

	"github.com/oleg-jukovec/go-dlm"
)

func main() {
	fmt.Println(dlm.Foo())
}
```

## API

| Call | Description |
| ---- | ----------- |
| `Foo() string` | Returns `"foo"`. A placeholder proving the module builds and imports; it goes away with the first real API. |

## License

[Beerware](LICENSE).
