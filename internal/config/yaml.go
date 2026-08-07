package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// 项目要求零第三方依赖，所以自己写了个 YAML 子集解析器。
// 支持：嵌套 map（靠缩进）、字符串/数字/布尔、以 - 开头的字符串数组、# 注释。
// 不支持：锚点、多行块、复杂嵌套数组——配置文件用不上，别硬塞。

type node struct {
	value    string
	list     []string
	children map[string]*node
	order    []string
}

func newNode() *node {
	return &node{children: map[string]*node{}}
}

func parseYAML(path string) (*node, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	root := newNode()
	// 缩进栈，记录每一层的缩进宽度和对应节点
	type frame struct {
		indent int
		n      *node
	}
	stack := []frame{{indent: -1, n: root}}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		raw := sc.Text()
		// tab 缩进会把层级算乱，统一换成两个空格
		raw = strings.ReplaceAll(raw, "\t", "  ")
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))

		// 退栈到当前缩进该挂的父节点
		for len(stack) > 1 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		parent := stack[len(stack)-1].n

		if strings.HasPrefix(trimmed, "- ") {
			item := stripComment(strings.TrimSpace(trimmed[2:]))
			parent.list = append(parent.list, unquote(item))
			continue
		}

		idx := strings.Index(trimmed, ":")
		if idx < 0 {
			return nil, fmt.Errorf("第 %d 行不是合法的 key: value —— %q", lineNo, trimmed)
		}
		key := strings.TrimSpace(trimmed[:idx])
		val := stripComment(strings.TrimSpace(trimmed[idx+1:]))

		child := newNode()
		if _, exists := parent.children[key]; !exists {
			parent.order = append(parent.order, key)
		}
		parent.children[key] = child
		if val != "" {
			child.value = unquote(val)
			// {key: val, ...} 内联式映射，拆成子节点挂到 child 上
			parseInlineMap(child, val)
		}
		stack = append(stack, frame{indent: indent, n: child})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return root, nil
}

// 去掉行尾注释。引号里的 # 不算注释，得先判断在不在引号内。
func stripComment(s string) string {
	inSingle, inDouble := false, false
	for i, r := range s {
		switch r {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble {
				// # 前面得有空格才算注释，不然会切坏 URL 里的锚点
				if i == 0 || s[i-1] == ' ' {
					return strings.TrimSpace(s[:i])
				}
			}
		}
	}
	return s
}

func unquote(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func (n *node) get(path ...string) *node {
	cur := n
	for _, p := range path {
		if cur == nil {
			return nil
		}
		cur = cur.children[p]
	}
	return cur
}

func (n *node) str(def string, path ...string) string {
	t := n.get(path...)
	if t == nil || t.value == "" {
		return def
	}
	return t.value
}

func (n *node) int(def int, path ...string) int {
	t := n.get(path...)
	if t == nil || t.value == "" {
		return def
	}
	v, err := strconv.Atoi(strings.TrimSpace(t.value))
	if err != nil {
		return def
	}
	return v
}

func (n *node) float(def float64, path ...string) float64 {
	t := n.get(path...)
	if t == nil || t.value == "" {
		return def
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(t.value), 64)
	if err != nil {
		return def
	}
	return v
}

func (n *node) bool(def bool, path ...string) bool {
	t := n.get(path...)
	if t == nil || t.value == "" {
		return def
	}
	switch strings.ToLower(strings.TrimSpace(t.value)) {
	case "true", "yes", "on", "1":
		return true
	case "false", "no", "off", "0":
		return false
	}
	return def
}

// parseInlineMap 处理 {key: val, ...} 这种 YAML 内联映射。
// 缩进式 YAML 没法把多层嵌套写在一行，所以配置文件里用这种写法省行数。
// 值里可能再包一层内联 map，递归处理（但太深没啥意义，本项目用不上）。
func parseInlineMap(n *node, val string) {
	val = strings.TrimSpace(val)
	if !strings.HasPrefix(val, "{") || !strings.HasSuffix(val, "}") {
		return
	}
	inner := strings.TrimSpace(val[1 : len(val)-1])
	if inner == "" {
		return
	}
	for _, part := range splitCSV(inner) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		idx := strings.Index(part, ":")
		if idx < 0 {
			continue
		}
		k := strings.TrimSpace(part[:idx])
		v := strings.TrimSpace(part[idx+1:])
		child := newNode()
		child.value = unquote(v)
		n.children[k] = child
		n.order = append(n.order, k)
		parseInlineMap(child, v)
	}
}

// splitCSV 按逗号切字符串，但引号里的逗号不切（否则会切坏 "hello, world"）。
func splitCSV(s string) []string {
	var parts []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	for _, r := range s {
		switch r {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
			cur.WriteRune(r)
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
			cur.WriteRune(r)
		case ',':
			if !inSingle && !inDouble {
				parts = append(parts, cur.String())
				cur.Reset()
				continue
			}
			cur.WriteRune(r)
		default:
			cur.WriteRune(r)
		}
	}
	parts = append(parts, cur.String())
	return parts
}

func (n *node) strList(path ...string) []string {
	t := n.get(path...)
	if t == nil {
		return nil
	}
	if len(t.list) > 0 {
		return append([]string(nil), t.list...)
	}
	// 也允许写成 a, b, c 这种一行式
	if t.value != "" {
		parts := strings.Split(t.value, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, unquote(p))
			}
		}
		return out
	}
	return nil
}
