package web

import (
	"embed"
	"io/fs"
)

//go:embed assets
var assets embed.FS

func FS() fs.FS {
	sub, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err)
	}
	return sub
}

func Index() []byte {
	b, err := assets.ReadFile("assets/index.html")
	if err != nil {
		return []byte("<!doctype html><title>QdPanel</title><h1>QdPanel UI is missing</h1>")
	}
	return b
}
