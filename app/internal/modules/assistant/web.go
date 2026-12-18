package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"agent_deck/internal/core/config"
	"github.com/chromedp/chromedp"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

type page struct {
	Origin, Text, Action, FormHash string
}

func (w Web) values() (map[string]string, error) {
	return w.formValues("", nil)
}

// FormPreview uses the same expansion as the submitted fields. Indentation
// keeps a multiline answer distinct from additional field names.
func (w Web) FormPreview(result string) (string, error) {
	if w.Fields == "" {
		return "", nil
	}
	var b strings.Builder
	_, err := w.formValues(result, &b)
	if err != nil {
		return "", err
	}
	return b.String(), nil
}

func (w Web) formValues(result string, preview *strings.Builder) (map[string]string, error) {
	const placeholder = "{{result}}"
	if len(w.Fields) > 16384 || len(result) > maxResult {
		return nil, ErrLimit
	}
	if !utf8.ValidString(w.Fields) || !utf8.ValidString(result) || strings.IndexByte(w.Fields, 0) >= 0 || strings.IndexByte(result, 0) >= 0 {
		return nil, ErrInput
	}
	result = strings.ReplaceAll(strings.ReplaceAll(result, "\r\n", "\n"), "\r", "\n")
	remaining := (256 << 10) - len(w.Fields)
	values := map[string]string{}
	for _, line := range strings.Split(w.Fields, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, v, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || len(key) > 128 || len(values) >= 30 || strings.Contains(line, "\r") || strings.Contains(key, placeholder) {
			return nil, ErrInput
		}
		if _, exists := values[key]; exists {
			return nil, ErrInput
		}
		if result != "" {
			remaining -= strings.Count(v, placeholder) * (len(result) - len(placeholder))
			if remaining < 0 {
				return nil, ErrLimit
			}
			v = strings.ReplaceAll(v, placeholder, result)
		}
		values[key] = v
		if preview != nil {
			if preview.Len() != 0 {
				preview.WriteByte('\n')
			}
			preview.WriteString(key)
			preview.WriteByte('=')
			preview.WriteString(strings.ReplaceAll(v, "\n", "\n  "))
		}
	}
	return values, nil
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host) && b.User == nil
}

// Public GETs can follow a limited number of same-origin redirects. Build a
// fresh request for each hop and retain the final URL for relative links.
func readPage(ctx context.Context, client *http.Client, u *url.URL) (*url.URL, string, error) {
	for hops := 0; hops <= 4; hops++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, "", ErrWeb
		}
		req.Header.Set("Accept", "text/html, application/xhtml+xml, text/plain")
		res, err := client.Do(req)
		if err != nil {
			return nil, "", ErrWeb
		}
		switch res.StatusCode {
		case 301, 302, 303, 307, 308:
			_ = res.Body.Close()
			target := res.Header.Get("Location")
			if u, err = pageURL(u, "", target); err != nil || target == "" {
				return nil, "", ErrWeb
			}
		default:
			defer res.Body.Close()
			if res.StatusCode < 200 || res.StatusCode >= 300 {
				return nil, "", ErrWeb
			}
			markup, e := decodePage(res)
			return u, markup, e
		}
	}
	return nil, "", ErrWeb
}

func decodePage(res *http.Response) (string, error) {
	content := res.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(content)
	if err != nil || mediaType != "text/html" && mediaType != "text/plain" && mediaType != "application/xhtml+xml" {
		return "", ErrWeb
	}
	dec, err := charset.NewReader(res.Body, content)
	if err != nil {
		return "", ErrWeb
	}
	const maxSize = 3 << 20
	raw, err := io.ReadAll(io.LimitReader(dec, maxSize+1))
	if err != nil || !utf8.Valid(raw) || len(raw) > maxSize {
		return "", ErrLimit
	}
	if mediaType == "text/plain" {
		return "<pre>" + html.EscapeString(string(raw)) + "</pre>", nil
	}
	return string(raw), nil
}
func hiddenText(attrs []html.Attribute) bool {
	for _, a := range attrs {
		switch a.Key {
		case "hidden", "inert":
			return true
		case "aria-hidden":
			if strings.EqualFold(a.Val, "true") {
				return true
			}
		case "style":
			for rule := range strings.SplitSeq(a.Val, ";") {
				key, value, ok := strings.Cut(rule, ":")
				if !ok {
					continue
				}
				key = strings.ToLower(strings.TrimSpace(key))
				value = strings.TrimSpace(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), "!important"))
				if key == "display" && value == "none" || key == "visibility" && (value == "hidden" || value == "collapse") || key == "opacity" && value == "0" {
					return true
				}
			}
		}
	}
	return false
}
func pageText(s string) (string, error) {
	root, e := html.Parse(strings.NewReader(s))
	if e != nil {
		return "", ErrWeb
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if b.Len() > maxText {
			return
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "head", "script", "style", "noscript", "template", "iframe", "svg", "object":
				return
			}
			if hiddenText(n.Attr) {
				return
			}
		}
		if n.Type == html.TextNode {
			if text := strings.Join(strings.Fields(n.Data), " "); text != "" {
				b.WriteString(text)
				b.WriteByte('\n')
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	if b.Len() > maxText {
		return "", ErrLimit
	}
	return strings.TrimSpace(b.String()), nil
}

// Use an isolated browser with a private pipe, no logged-in profile. The
// browser processes markup with no site scripts, frames, network or submit
// privileges. Only Go may fetch the selected public destinations.
type browserForm struct {
	Base   string
	Link   string
	Action string
	Shape  string
	Fields map[string]string
}

func browserPath() string {
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		dir := os.Getenv(env)
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, rel := range []string{"Microsoft/Edge/Application/msedge.exe", "Google/Chrome/Application/chrome.exe"} {
			p := filepath.Join(dir, rel)
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
				return p
			}
		}
	}
	return ""
}

func interact(ctx context.Context, markup, link string, fields map[string]string) (browserForm, error) {
	if err := ctx.Err(); err != nil {
		return browserForm{}, err
	}
	path := browserPath()
	if path == "" {
		return browserForm{}, ErrBrowser
	}
	profile, err := appcfg.MkdirTemp("assistant_browser_*")
	if err != nil {
		return browserForm{}, ErrBrowser
	}
	defer os.RemoveAll(profile)
	opts := append(chromedp.DefaultExecAllocatorOptions[:len(chromedp.DefaultExecAllocatorOptions):len(chromedp.DefaultExecAllocatorOptions)],
		chromedp.ExecPath(path), chromedp.UserDataDir(profile), chromedp.Flag("remote-debugging-pipe", true),
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND"), chromedp.Flag("disable-background-networking", true),
		chromedp.Flag("proxy-server", "http://127.0.0.1:1"), chromedp.Flag("proxy-bypass-list", "<-loopback>"))
	alloc, closeBrowser := chromedp.NewExecAllocator(ctx, opts...)
	defer closeBrowser()
	tab, closeTab := chromedp.NewContext(alloc)
	defer closeTab()
	payload, e := json.Marshal(map[string]any{"markup": markup, "link": link, "fields": fields})
	if e != nil {
		return browserForm{}, ErrWeb
	}
	expr := fmt.Sprintf(domInteraction, payload)
	res, err := chromedp.Run(tab, chromedp.Evaluate[browserForm](expr))
	if err != nil {
		if ctx.Err() != nil {
			return browserForm{}, ctx.Err()
		}
		return browserForm{}, ErrBrowser
	}
	return res, nil
}

// Use the original anchor and form elements. A restrictive CSP, an isolated
// profile and intercepting native navigation keep all I/O in the Go transport.
// Page scripts, external handlers and implicit form values get no authority.
const domInteraction = `(({markup,link,fields})=>{
 const doc=document;
 const policy=document.createElement("meta");
 policy.httpEquiv="Content-Security-Policy";
 policy.content="default-src 'none'; base-uri 'none'; form-action 'none'; frame-src 'none'; object-src 'none'";
 doc.head.append(policy);
 const parsed=new DOMParser().parseFromString(markup,"text/html");
 const base=parsed.querySelector("base[href]")?.getAttribute("href")||"";
 for(const n of parsed.querySelectorAll("script,meta,base,link,style,iframe,object,embed,svg,math,template,applet"))n.remove();
 for(const n of parsed.querySelectorAll("*")){
  if(n.hasAttribute("style")){
   const style=doc.createElement("span").style;
   style.cssText=n.getAttribute("style");
   if(style.display==="none"||["collapse","hidden"].includes(style.visibility)||style.opacity==="0")n.hidden=true;
  }
  for(const a of [...n.attributes]){
   if(a.name.startsWith("on")||["autofocus","style","src","srcset","ping","target","formtarget","formaction"].includes(a.name))n.removeAttribute(a.name);
  }
 }
 doc.body.replaceChildren(...parsed.body.childNodes);
 const norm=x=>x.trim().replace(/\s+/g," ");
 const visible=el=>!el.closest('[hidden],[inert],[aria-hidden="true" i]')&&el.getClientRects().length>0;
 if(link){
  const matches=[...doc.querySelectorAll("a[href]:not([download])")].filter(x=>visible(x)&&(norm(x.innerText)===norm(link)||x.getAttribute("aria-label")===link));
  if(matches.length!==1)throw Error("link");
  let href="";
  matches[0].addEventListener("click",e=>{e.preventDefault();href=e.currentTarget.getAttribute("href")},{once:true});
  matches[0].click();
  return {Base:base,Link:href};
 }
 const entries=Object.entries(fields);
 const forms=[...doc.forms].filter(form=>entries.every(([key])=>form.elements.namedItem(key)));
 if(forms.length!==1)throw Error("form");
 const form=forms[0];
 if(form.method.toLowerCase()!=="post" || form.enctype!=="application/x-www-form-urlencoded")throw Error("method");
 if(form.elements.length>256)throw Error("size");
 const shape=[form.id,form.getAttribute("name"),form.method,form.enctype,form.noValidate];
 for(const el of form.elements){
  if(el.required&&!Object.hasOwn(fields,el.name))throw Error("incomplete");
  const opts=el.options?[...el.options].map(o=>[o.value,norm(o.label),o.disabled]):null;
  const labels=el.labels?[...el.labels].map(l=>norm(l.textContent)):null;
  shape.push([el.name,el.type,el.required,el.disabled,el.readOnly,el.minLength,el.maxLength,el.pattern,el.min,el.max,el.step,el.placeholder,el.getAttribute("aria-label"),labels,opts]);
 }
 const signature=JSON.stringify(shape);
 if(signature.length>262144)throw Error("size");
 for(const [name,value] of entries){
  const el=form.elements.namedItem(name);
  if(!el||el.name!==name||!["text","search","email","url","tel","number","date","time","textarea","select-one"].includes(el.type)||!visible(el)||el.matches(":disabled")||el.readOnly)throw Error("field");
  el.value=value;
  el.dispatchEvent(new Event("input",{bubbles:true}));
  el.dispatchEvent(new Event("change",{bubbles:true}));
  if(el.value!==value || (el.maxLength>=0&&value.length>el.maxLength)||(value&&el.minLength>value.length)||!el.checkValidity())throw Error("validation");
 }
 let result;
 form.addEventListener('submit',e=>{
  e.preventDefault();
  const data=new FormData(form);
  if(entries.every(([name,value])=>data.getAll(name).length===1&&data.get(name)===value))
   result=Object.fromEntries(entries.map(([name])=>[name,data.get(name)]));
 },{once:true});
 HTMLFormElement.prototype.requestSubmit.call(form);
 if(!result)throw Error("submit");
 return {Base:base,Action:form.getAttribute("action")||"",Shape:signature,Fields:result};
})(%s)`

// Resolve page links against the original base while keeping both the base
// and the selected action on the exact approved origin.
func pageURL(origin *url.URL, base, target string) (*url.URL, error) {
	u := origin
	for _, part := range []string{base, target} {
		if part == "" {
			continue
		}
		if strings.ContainsAny(part, "\\\r\n") || len(part) > 8192 {
			return nil, ErrTarget
		}
		var err error
		if u, err = u.Parse(part); err != nil || !sameOrigin(origin, u) || u.Opaque != "" || len(u.String()) > 8192 {
			return nil, ErrTarget
		}
	}
	// A missing action submits to the document itself, even with a base.
	if target == "" {
		return origin, nil
	}
	return u, nil
}

func browse(ctx context.Context, w Web, result string, submit bool, proof ...string) (page, error) {
	client := publicClient()
	defer client.CloseIdleConnections()
	return visit(ctx, client, w, result, submit, proof...)
}
func visit(parent context.Context, client *http.Client, w Web, result string, submit bool, proof ...string) (out page, err error) {
	ctx, cancel := context.WithTimeout(parent, 75*time.Second)
	defer cancel()
	beforeSend := submit
	defer func() {
		if beforeSend && err != nil {
			err = noDelivery(err)
		}
	}()
	u, err := publicURL(w.URL)
	if err != nil {
		return page{}, ErrWeb
	}
	fields, err := w.formValues(result, nil)
	if err != nil {
		return page{}, err
	}
	if len(fields) > 0 && u.Scheme != "https" {
		return page{}, ErrWeb
	}
	if submit && (len(fields) == 0 || w.Link != "" || len(proof) != 2 || proof[0] == "" || proof[1] == "") {
		return page{}, ErrTarget
	}
	u, markup, err := readPage(ctx, client, u)
	if err != nil {
		return page{}, err
	}
	if w.Link != "" {
		f, e := interact(ctx, markup, w.Link, nil)
		if e != nil {
			return page{}, e
		}
		next, e := pageURL(u, f.Base, f.Link)
		if e != nil || f.Link == "" {
			return page{}, ErrWeb
		}
		u, markup, e = readPage(ctx, client, next)
		if e != nil {
			return page{}, e
		}
	}
	text, err := pageText(markup)
	if err != nil {
		return page{}, err
	}
	p := page{Origin: u.Host + u.EscapedPath(), Text: text}
	if len(fields) == 0 {
		if text == "" {
			return page{}, ErrWeb
		}
		return p, nil
	}
	f, err := interact(ctx, markup, "", fields)
	if err != nil {
		return page{}, err
	}
	action, err := pageURL(u, f.Base, f.Action)
	if err != nil || action.Fragment != "" || len(f.Fields) != len(fields) || f.Shape == "" {
		return page{}, ErrTarget
	}
	p.Action = action.String()
	p.FormHash = digest([]byte(u.String() + "\n" + p.Action + "\n" + f.Shape + "\n" + w.Fields))
	params := url.Values{}
	for k, v := range fields {
		if got, ok := f.Fields[k]; !ok || got != v {
			return page{}, ErrTarget
		}
		params.Set(k, v)
	}
	if !submit {
		return p, nil
	}
	if proof[0] != p.Action || proof[1] != p.FormHash {
		return page{}, ErrTarget
	}
	encoded := params.Encode()
	if len(encoded) > 1<<20 {
		return page{}, ErrLimit
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.Action, strings.NewReader(encoded))
	if err != nil {
		return page{}, ErrTarget
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", u.Scheme+"://"+u.Host)
	req.GetBody = nil
	if err = ctx.Err(); err != nil {
		return page{}, err
	}
	beforeSend = false
	resp, err := client.Do(req)
	if err != nil {
		return page{}, ErrSend
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return page{}, ErrSend
	}
	return p, nil
}
