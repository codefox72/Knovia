package knovia

import (
	"fmt"
	"html"
	"slices"
	"strings"
)

// A template contains only titles and sanitized page content. Parent indexes
// refer to this plan, never an existing page or an identifier from the client.
type templateNode struct {
	Title          string `json:"title"`
	HTML           string `json:"html"`
	Tags           string `json:"tags,omitempty"`
	Depth          int    `json:"depth"`
	parent         int
	source         int64
	metadataSource int64
	rich           bool
}

type templateBranch struct {
	key, title string
	children   []string
}

var projectSections = []templateBranch{
	{"requirements", "01 需求分析", []string{"用户需求", "需求规格说明书"}},
	{"design", "02 系统设计", []string{"总体架构", "数据库设计", "接口设计"}},
	{"development", "03 开发管理", []string{"开发计划", "编码规范"}},
	{"testing", "04 测试管理", []string{"测试方案", "测试报告"}},
	{"operations", "05 部署运维", []string{"部署手册", "运维手册"}},
	{"handover", "06 项目交付", []string{"验收报告", "交付清单"}},
}

func (c templateCommand) createsSpace() bool {
	return c.Template == "ops" || c.Template == "engineering" || strings.HasPrefix(c.Template, "space:")
}

func (c templateCommand) directory() bool {
	return c.Template == "project" || c.Template == "launch" || strings.HasPrefix(c.Template, "directory:")
}

func (c templateCommand) builtin(u User, date, space string) ([]templateNode, error) {
	tr := u.lang.text
	escape := html.EscapeString
	var pages []templateNode
	add := func(parent int, title, body, tags string) int {
		depth := 0
		if parent >= 0 {
			depth = pages[parent].Depth + 1
		}
		pages = append(pages, templateNode{Title: title, HTML: body, Tags: tags, Depth: depth, parent: parent})
		return len(pages) - 1
	}
	sections := func(items ...string) string {
		var out strings.Builder
		for _, heading := range items {
			fmt.Fprintf(&out, "<h2>%s</h2><p></p>", escape(tr(heading)))
		}
		return out.String()
	}
	table := func(headers ...string) string {
		var out strings.Builder
		out.WriteString("<table><tbody><tr>")
		for _, header := range headers {
			fmt.Fprintf(&out, "<th><p>%s</p></th>", escape(tr(header)))
		}
		return out.String() + "</tr><tr>" + strings.Repeat("<td><p></p></td>", len(headers)) + "</tr></tbody></table>"
	}
	if len(c.Skip) > 0 && c.Template != "project" {
		return nil, invalidTemplate
	}
	header := "<p>" + escape(space) + " · " + escape(u.Name) + " · " + date + "</p>"
	switch c.Template {
	case "project", "launch":
		root := add(-1, c.Name, header, "")
		add(root, tr("项目概述"), sections("目标和范围", "负责人", "关键日期"), "")
		if c.Template == "launch" {
			for _, title := range []string{"上线准备", "部署步骤", "回退方案", "上线验证"} {
				add(root, tr(title), sections("检查项目", "执行记录"), "")
			}
			break
		}
		skipped := 0
		for _, group := range projectSections {
			if slices.Contains(c.Skip, group.key) {
				skipped++
				continue
			}
			branch := add(root, tr(group.title), "", "")
			for _, child := range group.children {
				add(branch, tr(child), sections("目标和范围", "详细内容", "待确认事项"), "")
			}
		}
		if skipped != len(c.Skip) {
			return nil, invalidTemplate
		}
	case "ops", "engineering":
		group := func(tag, title, child, body string) {
			root := add(-1, tr(title), "", tr(tag))
			add(root, tr(child), body, tr(tag))
		}
		if c.Template == "ops" {
			group("值班", "值班管理", "交接须知", sections("当班事项", "待跟进事项", "交接确认"))
			group("发布", "发布管理", "发布流程", sections("上线准备", "部署步骤", "上线验证", "回退方案"))
			group("应急", "应急处置", "应急通讯录", table("职责", "联系人", "联系方式", "备注"))
		} else {
			group("需求", "需求管理", "用户需求", sections("目标和范围", "验收标准"))
			group("开发", "开发管理", "开发计划", table("任务", "负责人", "关键日期"))
			group("测试", "测试管理", "测试方案", sections("检查项目", "执行记录"))
		}
	case "incident":
		body := header + "<h2>" + tr("故障基本信息") + "</h2><p>" + escape(c.Name) + "</p>" + table("发生时间", "恢复时间", "影响范围", "等级") +
			"<h2>" + tr("故障现象") + "</h2><p>" + tr("用户遇到了什么问题？监控记录了什么？") + "</p><h2>" + tr("处理过程") + "</h2>" +
			table("时间", "操作人", "处理措施", "处理结果") + sections("原因分析") + "<h2>" + tr("后续改进") + "</h2><ul data-type=\"taskList\">"
		for _, task := range []string{"修复根因", "完善监控", "更新操作手册"} {
			body += "<li data-type=\"taskItem\" data-checked=\"false\"><p>" + tr(task) + "</p></li>"
		}
		add(-1, date+" - "+c.Name+" "+tr("故障复盘"), body+"</ul>", "")
	case "inspection":
		add(-1, date+" - "+c.Name+" "+tr("巡检记录"), header+table("检查项目", "处理结果", "备注"), "")
	case "meeting":
		add(-1, date+" - "+c.Name+" "+tr("会议纪要"), header+sections("参会成员", "讨论事项", "会议决议")+table("任务", "负责人", "关键日期"), "")
	case "manual":
		add(-1, c.Name+" "+tr("操作手册"), header+sections("适用范围", "前置条件", "操作步骤", "常见问题"), "")
	case "design":
		add(-1, c.Name+" "+tr("技术方案"), header+sections("目标和范围", "总体架构", "接口设计", "验收标准", "回退方案"), "")
	case "handover":
		add(-1, c.Name+" "+tr("项目交接"), header+sections("项目概述", "交付清单", "待跟进事项", "交接确认"), "")
	default:
		return nil, invalidTemplate
	}
	return pages, nil
}

func (node templateNode) content(pages []templateNode, index int, first int64) string {
	body := node.HTML
	if node.rich && node.source != 0 {
		return body
	}
	for i, child := range pages {
		if child.parent != index {
			continue
		}
		title := html.EscapeString(child.Title)
		if first == 0 {
			body += "<p>" + title + "</p>"
			continue
		}
		body += fmt.Sprintf("<p><a href=\"/?page=%d\">%s</a></p>", first+int64(i), title)
	}
	return body
}
