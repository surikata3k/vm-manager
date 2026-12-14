package main

import (
	"sort"
	"strings"
)

// libTree groups the VMs by the folders of the Workstation library.
// Folders with no VMs (in them or below) are left out.
type libTree struct {
	subfolders map[string][]Folder // parent ID -> folders
	vms        map[string][]VM     // parent ID -> VMs
	total      map[string]int      // folder ID -> VMs in it and below
	running    map[string]int
}

func newLibTree(vms []VM, folders map[string]Folder) libTree {
	t := libTree{
		subfolders: map[string][]Folder{},
		vms:        map[string][]VM{},
		total:      map[string]int{},
		running:    map[string]int{},
	}
	// The path of a folder up to the top, without loops; a parent that does not exist means the top.
	ancestors := func(id string) []string {
		var path []string
		seen := map[string]bool{}
		for id != "" && !seen[id] {
			f, ok := folders[id]
			if !ok {
				break
			}
			seen[id] = true
			path = append(path, id)
			id = f.Parent
		}
		return path
	}
	for _, v := range vms {
		path := ancestors(v.Parent)
		parent := ""
		if len(path) > 0 {
			parent = path[0]
		}
		v.Parent = parent
		t.vms[parent] = append(t.vms[parent], v)
		for _, id := range path {
			t.total[id]++
			if v.State == StateOn {
				t.running[id]++
			}
		}
	}
	for id, f := range folders {
		if t.total[id] == 0 {
			continue
		}
		parent := ""
		if p := ancestors(f.Parent); len(p) > 0 && !containsString(p, id) { // a loop goes to the top
			parent = p[0]
		}
		t.subfolders[parent] = append(t.subfolders[parent], f)
	}
	for _, list := range t.subfolders {
		sort.Slice(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	}
	for _, list := range t.vms {
		sortVMs(list)
	}
	return t
}

// moveOption is a destination of the move dialog.
type moveOption struct {
	id    string // folder ID; "" = top level
	label string // indented name
}

// folderOptions lists the top level and every library folder (empty ones too), in tree order.
func folderOptions(folders map[string]Folder) []moveOption {
	children := map[string][]Folder{}
	for _, f := range folders {
		parent := f.Parent
		if _, ok := folders[parent]; !ok {
			parent = ""
		}
		children[parent] = append(children[parent], f)
	}
	for _, list := range children {
		sort.Slice(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	}
	opts := []moveOption{{id: "", label: "(top level)"}}
	seen := map[string]bool{}
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		for _, f := range children[parent] {
			if seen[f.ID] {
				continue
			}
			seen[f.ID] = true
			opts = append(opts, moveOption{id: f.ID, label: strings.Repeat("   ", depth) + "▸ " + f.Name})
			walk(f.ID, depth+1)
		}
	}
	walk("", 0)
	// Folders caught in a parent loop are not reachable from the top: list them at the end.
	for _, list := range children {
		for _, f := range list {
			if !seen[f.ID] {
				seen[f.ID] = true
				opts = append(opts, moveOption{id: f.ID, label: "▸ " + f.Name})
			}
		}
	}
	return opts
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

type treeRow struct {
	folder    *Folder
	vm        *VM
	prefix    string // tree guides: "│  ├─ "
	collapsed bool
	total     int // folders: VMs in it and below
	running   int
}

// key identifies a row across refreshes.
func (r treeRow) key() string {
	if r.folder != nil {
		return "folder:" + r.folder.ID
	}
	return "vm:" + vmKey(r.vm.Path)
}

// buildTree flattens the tree into rows: folders first, then VMs, both sorted by name.
func buildTree(vms []VM, folders map[string]Folder, collapsed map[string]bool) []treeRow {
	t := newLibTree(vms, folders)
	var rows []treeRow
	var walk func(parent, guides string, depth int)
	walk = func(parent, guides string, depth int) {
		if depth > 50 {
			return
		}
		subs, list := t.subfolders[parent], t.vms[parent]
		n := len(subs) + len(list)
		for i := 0; i < n; i++ {
			last := i == n-1
			prefix, childGuides := "", ""
			if parent != "" {
				prefix, childGuides = guides+"├─ ", guides+"│  "
				if last {
					prefix, childGuides = guides+"└─ ", guides+"   "
				}
			}
			if i < len(subs) {
				f := subs[i]
				rows = append(rows, treeRow{folder: &f, prefix: prefix, collapsed: collapsed[f.ID],
					total: t.total[f.ID], running: t.running[f.ID]})
				if !collapsed[f.ID] {
					walk(f.ID, childGuides, depth+1)
				}
				continue
			}
			v := list[i-len(subs)]
			rows = append(rows, treeRow{vm: &v, prefix: prefix})
		}
	}
	walk("", "", 0)
	return rows
}
