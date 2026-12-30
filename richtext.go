package main

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Filtre des textes mis en forme : même liste blanche que l'éditeur, mais appliquée par le serveur.

var tagMap = map[string]string{"p": "p", "div": "p", "br": "br", "b": "strong", "strong": "strong", "i": "em", "em": "em", "u": "u", "ins": "u", "s": "s", "strike": "s", "del": "s", "h1": "h1", "h2": "h2", "h3": "h3", "h4": "h3", "h5": "h3", "h6": "h3", "ul": "ul", "ol": "ol", "li": "li", "a": "a", "hr": "hr", "span": "span", "code": "code", "blockquote": "blockquote", "img": "img"}
var dropTag = map[string]bool{"script": true, "style": true, "template": true, "iframe": true, "object": true, "embed": true, "svg": true, "math": true, "head": true, "title": true, "meta": true, "link": true, "noscript": true, "textarea": true, "select": true, "button": true}

var color = regexp.MustCompile(`(?i)^(#[0-9a-f]{3,8}|rgba?\([\d\s,.%]+\)|[a-z]{3,20})$`)
var cssOK = map[string]*regexp.Regexp{
	"color": color, "background-color": color,
	"font-size":       regexp.MustCompile(`^(x-small|small|medium|large|x-large|xx-large|\d{1,2}(\.\d+)?(px|pt))$`),
	"text-align":      regexp.MustCompile(`^(center|right|justify)$`),
	"font-weight":     regexp.MustCompile(`^(normal|bold|[4-9]00)$`),
	"font-style":      regexp.MustCompile(`^(normal|italic)$`),
	"text-decoration": regexp.MustCompile(`^(underline|line-through|underline line-through)$`),
}
var urlOK = regexp.MustCompile(`(?i)^((https?://|mailto:)[^\s"<>]+|\{\w+\})$`)
var varRe = regexp.MustCompile(`\{(\w+)\}`)

func attr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val
		}
	}
	return ""
}

func parseRich(src string) []*html.Node {
	l, err := html.ParseFragment(strings.NewReader(src), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return nil
	}
	return l
}

// renderRich filtre le HTML et, si vars n'est pas nil, remplace les informations entre accolades.
func renderRich(src string, vars map[string]string) string {
	var b strings.Builder
	center := false
	var walk func(n *html.Node, link bool)
	kids := func(n *html.Node, link bool) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, link)
		}
	}
	walk = func(n *html.Node, link bool) {
		if n.Type == html.TextNode {
			b.WriteString(fillText(n.Data, vars, link))
			return
		}
		if n.Type != html.ElementNode || dropTag[n.Data] {
			return
		}
		t := tagMap[n.Data]
		switch t {
		case "":
			if n.Data == "center" && !center {
				if !hasBlock(n) { // texte directement dans <center>
					b.WriteString(`<p style="text-align: center">`)
					kids(n, link)
					b.WriteString("</p>")
					return
				}
				center = true
				kids(n, link)
				center = false
				return
			}
			kids(n, link)
			return
		case "br", "hr":
			b.WriteString("<" + t + ">")
			return
		case "img":
			if s := attr(n, "src"); urlOK.MatchString(s) && strings.HasPrefix(strings.ToLower(s), "https:") {
				b.WriteString(`<img src="` + html.EscapeString(s) + `" alt="` + html.EscapeString(attr(n, "alt")) + `" style="max-width: 100%">`)
			}
			return
		}
		if t == "p" && hasBlock(n) {
			kids(n, link)
			return
		}
		a := ""
		if t == "a" {
			u := strings.TrimSpace(attr(n, "href"))
			if !urlOK.MatchString(u) {
				kids(n, link)
				return
			}
			if vars != nil {
				u = fill(u, vars)
				if !urlOK.MatchString(u) || strings.HasPrefix(u, "{") {
					kids(n, link)
					return
				}
			}
			a = ` href="` + html.EscapeString(u) + `"`
			link = true
		}
		st := []string{}
		for _, d := range strings.Split(attr(n, "style"), ";") {
			k, v, ok := strings.Cut(d, ":")
			k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
			if k == "text-decoration-line" {
				k = "text-decoration"
			}
			if re := cssOK[k]; ok && re != nil && re.MatchString(v) {
				st = append(st, k+": "+v)
			}
		}
		if center && (t == "p" || t[0] == 'h') {
			st = append(st, "text-align: center")
		}
		if len(st) > 0 {
			a += ` style="` + html.EscapeString(strings.Join(st, "; ")) + `"`
		}
		if n.FirstChild == nil {
			return // élément vide laissé par la conversion ; une ligne vide voulue contient <br>
		}
		b.WriteString("<" + t + a + ">")
		kids(n, link)
		b.WriteString("</" + t + ">")
	}
	// le texte resté hors paragraphe est regroupé dans un paragraphe
	var out strings.Builder
	run := ""
	flush := func() {
		if strings.TrimSpace(strings.ReplaceAll(run, "<br>", "")) != "" {
			out.WriteString("<p>" + strings.TrimSpace(run) + "</p>")
		}
		run = ""
	}
	for _, n := range parseRich(src) {
		b.Reset()
		walk(n, false)
		if n.Type == html.ElementNode && (blockTag[n.Data] || hasBlock(n)) {
			flush()
			out.WriteString(b.String())
		} else {
			run += b.String()
		}
	}
	flush()
	return out.String()
}

var blockTag = map[string]bool{"p": true, "div": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "ul": true, "ol": true, "li": true, "hr": true, "blockquote": true, "table": true, "center": true}

func hasBlock(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if blockTag[c.Data] && c.Type == html.ElementNode || hasBlock(c) {
			return true
		}
	}
	return false
}

func cleanRich(src string) string { return renderRich(src, nil) }

func fill(t string, vars map[string]string) string {
	return varRe.ReplaceAllStringFunc(t, func(m string) string {
		if v, ok := vars[m[1:len(m)-1]]; ok {
			return v
		}
		return m
	})
}

func fillText(t string, vars map[string]string, link bool) string {
	if vars == nil {
		return html.EscapeString(t)
	}
	var b strings.Builder
	p := 0
	for _, m := range varRe.FindAllStringSubmatchIndex(t, -1) {
		v, ok := vars[t[m[2]:m[3]]]
		if !ok {
			continue
		}
		b.WriteString(html.EscapeString(t[p:m[0]]))
		p = m[1]
		e := html.EscapeString(v)
		if !link && (strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "http://")) {
			b.WriteString(`<a href="` + e + `">` + e + `</a>`)
		} else {
			b.WriteString(e)
		}
	}
	b.WriteString(html.EscapeString(t[p:]))
	return b.String()
}

// plainRich : version texte d'un message, avec l'adresse des liens.
func plainRich(src string) string {
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			return
		}
		switch n.Data {
		case "br":
			b.WriteString("\n")
		case "li":
			b.WriteString("- ")
		case "hr":
			b.WriteString("---\n\n")
		}
		at := b.Len()
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		switch n.Data {
		case "a":
			if u := strings.TrimPrefix(attr(n, "href"), "mailto:"); u != "" && b.String()[at:] != u {
				b.WriteString(" (" + u + ")")
			}
		case "li":
			b.WriteString("\n")
		case "p", "h1", "h2", "h3", "ul", "ol", "blockquote":
			b.WriteString("\n\n")
		}
	}
	for _, n := range parseRich(src) {
		walk(n)
	}
	return strings.TrimSpace(regexp.MustCompile(`\n{3,}`).ReplaceAllString(b.String(), "\n\n"))
}
