package database

import (
	"fmt"
	"strings"
)

// identityDDLFields 只拆分本次升级需要保留的建表定义，不解释或重写业务表达式。
// 引号、转义和括号内的逗号必须原样保留，CHECK、外键及默认值随表一并复制。
func identityDDLFields(ddl string) ([]string, error) {
	start, end := strings.IndexByte(ddl, '('), strings.LastIndexByte(ddl, ')')
	if start < 0 || end <= start {
		return nil, fmt.Errorf("建表定义缺少字段列表")
	}
	body := ddl[start+1 : end]
	var fields []string
	depth, begin := 0, 0
	var quote byte
	for i := 0; i < len(body); i++ {
		c := body[i]
		if quote != 0 {
			if c == quote {
				if i+1 < len(body) && body[i+1] == quote {
					i++
				} else {
					quote = 0
				}
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '[':
			quote = ']'
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				return nil, fmt.Errorf("建表定义括号不完整")
			}
		case ',':
			if depth == 0 {
				fields = append(fields, strings.TrimSpace(body[begin:i]))
				begin = i + 1
			}
		}
	}
	if quote != 0 || depth != 0 {
		return nil, fmt.Errorf("建表定义引号或括号不完整")
	}
	fields = append(fields, strings.TrimSpace(body[begin:]))
	return fields, nil
}
