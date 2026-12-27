package review

import (
	"errors"
	"strings"
	"unicode/utf8"
)

type Tag struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Tags and ratings belong to the closing, including lots added by later imports.
func NormalizeTags(tags []Tag) ([]Tag, error) {
	seen := make(map[Tag]bool)
	unique := make([]Tag, 0, len(tags))
	for _, tag := range tags {
		tag.Name = strings.Join(strings.Fields(tag.Name), " ")
		if (tag.Kind != "improve" && tag.Kind != "repeat") || tag.Name == "" || utf8.RuneCountInString(tag.Name) > 32 {
			return nil, errors.New("请选择标签类别，名称限 1–32 个字符")
		}
		key := Tag{Kind: tag.Kind, Name: strings.ToLower(tag.Name)}
		if !seen[key] {
			unique = append(unique, tag)
			seen[key] = true
		}
	}
	return unique, nil
}
