package config

import (
	"bytes"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// mergeConfigYAML returns the existing config.yaml with cfg's values written
// into it, so a save keeps the user's comments, key order, and keys this
// version doesn't know. ok is false when existing isn't a YAML mapping; the
// caller then writes the file fresh.
func mergeConfigYAML(existing []byte, cfg *Config) (out []byte, ok bool, err error) {
	if out, ok, err = mergeInto(existing, cfg, false); err != nil || !ok || says(out, cfg) {
		return out, ok, err
	}
	// An anchor's value changed or moved below its alias: write the values out.
	return mergeInto(existing, cfg, true)
}

// says reports whether a config file reads back as cfg.
func says(file []byte, cfg *Config) bool {
	var back Config
	if yaml.Unmarshal(file, &back) != nil {
		return false
	}
	got, err := yaml.Marshal(back)
	if err != nil {
		return false
	}
	want, err := yaml.Marshal(cfg)
	return err == nil && bytes.Equal(got, want)
}

func mergeInto(existing []byte, cfg *Config, expand bool) (out []byte, ok bool, err error) {
	var doc yaml.Node
	if yaml.Unmarshal(existing, &doc) != nil || doc.Kind != yaml.DocumentNode ||
		len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, false, nil
	}
	if expand {
		expandAliases(&doc)
	}
	var src yaml.Node
	if err := src.Encode(cfg); err != nil {
		return nil, false, err
	}
	mergeMapping(doc.Content[0], &src, reflect.TypeOf(*cfg))
	out, err = yaml.Marshal(&doc)
	return out, err == nil, err
}

// mergeMapping writes src's entries into dst, where t is the Go type both
// decode to. A struct field or map entry that dst has and src lacks is
// dropped (zeroed, or a migrated legacy key); a key t doesn't know is kept.
func mergeMapping(dst, src *yaml.Node, t reflect.Type) {
	inSrc := map[string]bool{}
	for i := 0; i+1 < len(src.Content); i += 2 {
		k, v := src.Content[i], src.Content[i+1]
		inSrc[k.Value] = true
		j := mappingIndex(dst, k.Value)
		if j < 0 {
			dst.Content = append(dst.Content, k, v)
			continue
		}
		ct, _ := childType(t, k.Value)
		mergeValue(dst.Content[j+1], v, ct)
	}
	kept := dst.Content[:0]
	for i := 0; i+1 < len(dst.Content); i += 2 {
		k := dst.Content[i]
		if _, known := childType(t, k.Value); known && !inSrc[k.Value] {
			continue
		}
		kept = append(kept, k, dst.Content[i+1])
	}
	dst.Content = kept
}

// mergeValue writes src into dst, where t (nil when unknown) is the Go type
// both decode to. Mappings merge key by key and same-length lists of
// mappings item by item, so comments inside survive; anything else is
// replaced unless unchanged, keeping dst's own comments.
func mergeValue(dst, src *yaml.Node, t reflect.Type) {
	switch {
	case t != nil && dst.Kind == yaml.MappingNode && src.Kind == yaml.MappingNode &&
		(t.Kind() == reflect.Struct || t.Kind() == reflect.Map):
		mergeMapping(dst, src, t)
		return
	case t != nil && t.Kind() == reflect.Slice && dst.Kind == yaml.SequenceNode && src.Kind == yaml.SequenceNode && isNamed(t.Elem()):
		mergeNamed(dst, src, deref(t.Elem()))
		return
	case t != nil && t.Kind() == reflect.Slice && dst.Kind == yaml.SequenceNode && src.Kind == yaml.SequenceNode &&
		len(dst.Content) == len(src.Content):
		for i := range dst.Content {
			mergeValue(dst.Content[i], src.Content[i], deref(t.Elem()))
		}
		return
	}
	if sameValue(dst, src) {
		return
	}
	head, line, foot := dst.HeadComment, dst.LineComment, dst.FootComment
	*dst = *src
	dst.HeadComment, dst.LineComment, dst.FootComment = head, line, foot
}

// isNamed tells a list of things with a name (rules, local teams) from others.
func isNamed(t reflect.Type) bool {
	if t = deref(t); t.Kind() != reflect.Struct {
		return false
	}
	_, ok := childType(t, "name")
	return ok
}

// mergeNamed writes a list of named items, each into the one that had its name,
// so a comment moves along with its rule. A new name takes the item at its
// place when that one's name is gone: it was renamed.
func mergeNamed(dst, src *yaml.Node, t reflect.Type) {
	name := func(n *yaml.Node) string {
		if i := mappingIndex(n, "name"); i >= 0 {
			return n.Content[i+1].Value
		}
		return ""
	}
	old, used := slices.Clone(dst.Content), map[int]bool{}
	find := func(want string) int {
		return slices.IndexFunc(old, func(n *yaml.Node) bool {
			return n.Kind == yaml.MappingNode && name(n) == want && !used[slices.Index(old, n)]
		})
	}
	kept := map[string]bool{}
	for _, item := range src.Content {
		kept[name(item)] = true
	}
	out := make([]*yaml.Node, len(src.Content))
	for i, item := range src.Content {
		j := find(name(item))
		if j < 0 && i < len(old) && old[i].Kind == yaml.MappingNode && !used[i] && !kept[name(old[i])] {
			j = i
		}
		if out[i] = item; j >= 0 {
			used[j] = true
			mergeValue(old[j], item, t)
			out[i] = old[j]
		}
	}
	dst.Content = out
	if len(old) == 0 {
		dst.Style = 0 // "[]" would put the items on one line
	}
}

// expandAliases puts what an alias stands for in its place and drops the anchors.
func expandAliases(n *yaml.Node) {
	for i, c := range n.Content {
		if c.Kind == yaml.AliasNode && c.Alias != nil {
			n.Content[i] = clone(c.Alias)
		}
		expandAliases(n.Content[i])
	}
	n.Anchor = ""
	if n.Kind == yaml.MappingNode {
		inlineMerges(n)
	}
}

// inlineMerges writes out what a mapping takes over with <<, so that a key of
// it can be dropped. Its own keys go first, then the earliest of a list.
func inlineMerges(n *yaml.Node) {
	var own, merged []*yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch {
		case k.Tag != "!!merge":
			own = append(own, k, v)
		case v.Kind == yaml.SequenceNode:
			for _, m := range v.Content {
				merged = append(merged, m.Content...)
			}
		default:
			merged = append(merged, v.Content...)
		}
	}
	n.Content = own
	for i := 0; i+1 < len(merged); i += 2 {
		if mappingIndex(n, merged[i].Value) < 0 {
			n.Content = append(n.Content, clone(merged[i]), clone(merged[i+1]))
		}
	}
}

func clone(n *yaml.Node) *yaml.Node {
	c := *n
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, x := range n.Content {
		c.Content[i] = clone(x)
	}
	return &c
}

func mappingIndex(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// childType is the Go type of key inside t, and whether t knows the key at
// all: every key of a map, the yaml-tagged fields of a struct.
func childType(t reflect.Type, key string) (reflect.Type, bool) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Map:
		return deref(t.Elem()), true
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name, opts, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if strings.Contains(opts, "inline") {
				if ct, ok := childType(f.Type, key); ok {
					return ct, true
				}
				continue
			}
			if name == "" {
				name = strings.ToLower(f.Name)
			}
			if name == key {
				return deref(f.Type), true
			}
		}
	}
	return nil, false
}

func deref(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

// sameValue reports whether two nodes hold the same data, ignoring style and
// comments, so an unchanged list or block keeps the user's formatting.
func sameValue(a, b *yaml.Node) bool {
	for a.Kind == yaml.AliasNode && a.Alias != nil {
		a = a.Alias
	}
	for b.Kind == yaml.AliasNode && b.Alias != nil {
		b = b.Alias
	}
	if a.Kind != b.Kind || a.Value != b.Value || len(a.Content) != len(b.Content) {
		return false
	}
	for i := range a.Content {
		if !sameValue(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}
