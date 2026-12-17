package jsroutes

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

const site = "https://app.test/"

// run resolves scripts written as "name: source", as a page loads them,
// and returns each route as "METHOD path".
func run(t *testing.T, scripts ...string) ([]string, Result) {
	t.Helper()
	var in []Script
	for _, s := range scripts {
		name, src, _ := strings.Cut(s, ": ")
		in = append(in, Script{URL: site + name, Source: src})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	res := Resolve(ctx, in, join)
	var got []string
	for _, r := range res.Routes {
		got = append(got, strings.TrimSpace(r.Method+" "+r.Path))
	}
	slices.Sort(got)
	return got, res
}

func join(from, spec string) string {
	u, err := url.Parse(from)
	if err != nil {
		return spec
	}
	r, err := u.Parse(spec)
	if err != nil {
		return spec
	}
	return r.String()
}

// TestResolve pairs each rule's positive case with a near miss.
func TestResolve(t *testing.T) {
	cases := []struct {
		name    string
		scripts []string
		want    []string
	}{
		// one scope
		// shapes from real Rails apps (lobsters, maybe, once-campfire, @rails/request.js)
		{"options given a default keep the call's method", []string{"a.js: const w=(url,params)=>{params=params||{};params['headers']=params['headers']||new Headers;return fetch(url,params)};w('/comments/'+id+'/delete',{method:'post'});w('/comments/'+id+'/reply')"}, []string{"GET /comments/{x}/reply", "POST /comments/{x}/delete"}},
		{"options given a default with ??= and if", []string{"a.js: function w(u,o){o??={};return fetch(u,o)}function v(u,o){if(!o)o={};return fetch(u,o)}w('/api/a/list',{method:'PUT'});v('/api/b/list',{method:'PATCH'})"}, []string{"PATCH /api/b/list", "PUT /api/a/list"}},
		{"options given another value are unknown", []string{"a.js: function w(u,o){o=o||{method:'DELETE'};return fetch(u,o)}function v(u,o){o=cfg;return fetch(u,o)}w('/api/a/list',{method:'PUT'});v('/api/b/list',{method:'PATCH'})"}, []string{"/api/a/list", "/api/b/list"}},
		{"a request object made with its method first", []string{`a.js: class FetchRequest{constructor(t,e,n={}){this.method=t;this.url=e}async perform(){const t=window.Turbo?window.Turbo.fetch:window.fetch;return t(this.url,{method:this.method})}}async function i(t,e){const n=new FetchRequest("post",t,e);return n.perform()}export{i as post};i("/unfurl_link",{body:b});new FetchRequest("PUT","/api/items/old")`}, []string{"POST /unfurl_link", "PUT /api/items/old"}},
		// a constructor makes a request only where the scripts define it and
		// its code sends one: a builtin, a label, or code that sends nothing
		// is no request
		{"a constructor that is not a request", []string{`a.js: class Item{constructor(m,u){this.m=m;this.u=u}fetch(){return 1}}sel.add(new Option("Delete","/posts/"+id+"/delete"));new URL("delete","https://api.example.com/items/");new ui.MenuItem("put","/settings/profile/update");new Item("post","/settings/profile/save");new FetchRequest("post","/api/analytics");class Store{constructor(m,u){this.u=u}load(){return this.db.fetch(this.u)}}new Store("get","/api/items/list")`}, nil},
		{"a method written as a label is no request", []string{`a.js: class R{constructor(m,u){this.u=u}go(){return fetch(this.u)}}new R("Delete","/posts/old/delete")`}, nil},
		{"a constructor given a method that is not first is no request", []string{`a.js: const r=new Route("/api/items/list","post");const q=new Thing(m,"/api/other/list")`}, nil},
		{"a verb imported from a module not read is no request", []string{`a.js: import{post,destroy as d}from"@rails/request.js";import{get}from"idb-keyval";post("/api/analytics");d("/api/items/old");get("/api/users")`}, nil},
		{"a verb imported from a module read is read there", []string{`a.js: export function post(u){return fetch("/v2"+u,{method:"POST"})}`, `b.js: import{post}from"./a.js";post("/users/list")`}, []string{"POST /v2/users/list"}},
		{"a local function named as a verb is no request", []string{`a.js: function post(u){store.push(u)}post("/users/list")`}, nil},
		{"a scoped package's name is no route", []string{`a.js: function fe$3(t,e){const n=de$3.maybeFromEditor(t);if(!n)return;const i=n.extensionNameMap.get(e);return i?i.getExtensionDependency():void 0}class K{insertNewAfter(t,e=true){if(!fe$3(Zs(),"@lexical/code")){return 1}}}fetch("/@alice/statuses")`}, []string{"GET /@alice/statuses"}},
		{"another binding of defaulted options makes them unknown", []string{"a.js: function w(u,o){o=o||{};[o]=list;return fetch(u,o)}w('/api/a/list',{method:'PUT'})"}, []string{"/api/a/list"}},
		{"a verb imported from a module read but not sending there", []string{`a.js: export function post(u){queue.push(u)}`, `b.js: import{post}from"./a.js";post("/users/list")`}, nil},
		{"a call that fills a function with a base is no request of its own", []string{`a.js: const w=(u,o)=>fetch("/api"+u,o);const h=()=>{w("/users/list",{method:"post"})};document.addEventListener("click",h);w("/users/"+id,{method:"post"})`}, []string{"POST /api/users/list", "POST /api/users/{x}"}},
		// unknown values with nothing of a name between them are one value,
		// as one unknown is; known text before an unknown last part is not
		{"unknown values joined in a last segment", []string{"a.js: fetch(\"/apis/storage/\"+a+b);fetch(`/apis/items/${a}:${b}`);fetch(`/apis/files/${a}.${b}`)"}, []string{"GET /apis/files/{x}", "GET /apis/items/{x}", "GET /apis/storage/{x}"}},
		{"an instance field of unknown values joined", []string{"a.js: const u=`/apis/user-storage`;function g(e){return fetch(u+e.url,{method:e.method})}class h{constructor(e){this.n=`${e}:${this.k}`}f(){return g({url:`/${this.n}`,method:\"GET\"})}}"}, []string{"GET /apis/user-storage/{x}"}},
		{"known text before an unknown last part", []string{"a.js: fetch(\"/apis/items/x\"+a+\":\"+b);fetch(\"/apis/items/\"+a+\"1\"+b);fetch(`/${a}${b}`)"}, nil},
		{"a parameter and an extension in a segment", []string{"a.js: class S{get(id){return fetch(`/currencies/${id}.json`).then(r=>r.json())}}"}, []string{"GET /currencies/{x}.json"}},
		{"a parameter and other text in a segment is not read", []string{"a.js: function a(p){return fetch('/api/users'+p)}function b(p){return fetch(`/xl/comments${p}.xml`)}"}, nil},
		{"a host that runs into an unknown", []string{"a.js: const p=x?'next':`v${V.major}`;fetch(`https://${p}.angular.dev`+'/errors/list');fetch(`https://api${n}.example.com/v1/items`)"}, []string{"GET https://next.angular.dev/errors/list"}},
		{"a base and an object's member", []string{`a.js: const b="workshop/",r={X:"api/m/report"};const u=b+r.X;get(u)`}, []string{"workshop/api/m/report"}},
		{"nested object", []string{`a.js: const c={api:{base:"/v2"}};x(c.api.base+"/users/list")`}, []string{"/v2/users/list"}},
		{"a member written as a name", []string{`a.js: const N="/api",o={b:N,c:{d:1}};fetch(o.b+"/users/list")`}, []string{"GET /api/users/list"}},
		{"a member a spread may set", []string{`a.js: const N="/api",o={b:N,...more};fetch(o.b+"/users/list")`}, nil},
		// a helper returns what its call gives it
		{"a helper given its arguments", []string{"a.js: const n=(a,b)=>`${a}/${b}`;axios.get(n(\"/api/labels\",id))"}, []string{"GET /api/labels/{x}"}},
		{"an array joined", []string{`a.js: const n=(a,b)=>[a,b].join("/");axios.delete(n("/api/labels",id))`}, []string{"DELETE /api/labels/{x}"}},
		{"a rest parameter joined, as many as a call gives", []string{`a.js: const n=(e,...t)=>[e,...t.map(e=>encodeURIComponent(e))].join("/");axios.get(n("/api/labels"));axios.put(n("/api/labels",a,b))`}, []string{"GET /api/labels", "PUT /api/labels/{x}/{x}"}},
		{"a helper's argument a call leaves out is unknown", []string{`a.js: const H=e=>e;const V=H();const API="/api";fetch(API+"/users/"+V)`}, []string{"GET /api/users/{x}"}},
		{"a whole URL sent is a route", []string{`a.js: fetch("/api/users")`}, []string{"GET /api/users"}},
		{"a whole URL not sent is the literal reader's", []string{`a.js: x("/api/users")`}, nil},
		{"a name sent alone", []string{`a.js: const b="/api/users";fetch(b)`}, []string{"GET /api/users"}},
		{"a name alone not sent", []string{`a.js: const b="/api/users";g(b)`}, nil},
		{"a base sent as it is", []string{`a.js: class S{b="/rest/verdict";c(t){return this.h.post(this.b,{t})}}`}, []string{"POST /rest/verdict"}},

		// every way a name is rebound
		{"a parameter of the same name", []string{`a.js: var e="/api";function f(e){return e+"/x/y"}`}, nil},
		{"an arrow's parameter", []string{`a.js: var e="/api";const g=e=>e+"/x/y"`}, nil},
		{"an arrow's parameters", []string{`a.js: var e="/api";const g=(t,e)=>e+"/x/y"`}, nil},
		{"a default parameter's name", []string{`a.js: var e="/api";function f(t,e="/v"){return e+"/x/y"}`}, nil},
		{"destructured again", []string{`a.js: var e="/api";[e]=arr;fetch(e+"/x/y")`}, nil},
		{"an object pattern", []string{`a.js: var e="/api";({e}=o);fetch(e+"/x/y")`}, nil},
		{"a catch", []string{`a.js: var e="/api";try{}catch(e){fetch(e+"/x/y")}`}, nil},
		{"a loop", []string{`a.js: var e="/api";for(const e of l)fetch(e+"/x/y")`}, nil},
		{"a compound assignment", []string{`a.js: var b="/api";b+="/v2";fetch(b+"/x/y")`}, nil},
		{"assigned twice", []string{`a.js: var b="/api";b="/v2";fetch(b+"/x/y")`}, nil},
		{"a function of the same name", []string{`a.js: var a="/api";function a(){};fetch(a+"/x/y")`}, nil},
		{"a let in a block", []string{`a.js: const a="/api";{let a=q;fetch(a+"/x/y")}`}, nil},
		{"a var inside a function", []string{`a.js: var a;a="/api";function f(){var a;fetch(a+"/x/y")}`}, nil},
		{"declared at the top, given its value later", []string{`a.js: var a,b;a="/api";fetch(a+"/x/y")`}, []string{"GET /api/x/y"}},
		{"declared in a list past brackets", []string{`a.js: (function(){var r=f(1),o=g({a:[1,2]},(x)=>x),l="/api",d={get:function(e){return h.get(""+l+e)}};d.get("/tags")})()`}, []string{"GET /api/tags"}},
		{"given its value in a function, declared outside", []string{`a.js: var j,q;var init=()=>{j={h:"/api"}};h.get(j.h+"/tags")`}, []string{"GET /api/tags"}},
		{"declared in a list past brackets, a name outside of the same", []string{`a.js: var l="/wrong";(function(){var r=f(1),o=g({a:[1,2]},(x)=>x),l="/api";h.get(l+"/tags")})()`}, []string{"GET /api/tags"}},
		{"declared at the top twice", []string{`a.js: var a;var a;a="/api";fetch(a+"/x/y")`}, nil},

		// what can change an object
		{"a member written", []string{`a.js: const c={b:"/api"};c.b="/v2";fetch(c.b+"/x/y")`}, nil},
		{"a member written through a path", []string{`a.js: const c={a:{b:"/api"}};c.a.b="/v2";fetch(c.a.b+"/x/y")`}, nil},
		{"given to another name", []string{`a.js: const c={b:"/api"};const d=c;d.b="/v2";fetch(c.b+"/x/y")`}, nil},
		{"given to a call", []string{`a.js: const c={b:"/api"};Object.assign(c,{b:"/v"});fetch(c.b+"/x/y")`}, nil},
		{"spread", []string{`a.js: const c={b:"/api"};const d={...c};fetch(c.b+"/x/y")`}, nil},
		{"put in another object", []string{`a.js: const c={b:"/api"};const d={c};fetch(c.b+"/x/y")`}, nil},
		{"a member deleted", []string{`a.js: const c={b:"/api"};delete c.b;fetch(c.b+"/x/y")`}, nil},
		{"read only", []string{`a.js: const c={b:"/api"};fetch(c.b+"/x/y");g(c.b)`}, []string{"GET /api/x/y"}},
		{"a getter is left out, the rest kept", []string{`a.js: const c={get g(){return "/x"},b:"/api"};fetch(c.b+"/x/y");fetch(c.g+"/z/w")`}, []string{"GET /api/x/y"}},

		// classes
		{"a field and this", []string{`a.js: class S{b="/api/users";get(i){return this.h.get(this.b+"/"+i)}}`}, []string{"GET /api/users/{x}"}},
		{"a field from another field", []string{`a.js: const env={host:"."};class S{h=env.host;b=this.h+"/rest/basket";co(i){return this.c.post(this.b+"/"+i+"/checkout")}}`}, []string{"POST /rest/basket/{x}/checkout"}},
		{"this.X in a constructor", []string{`a.js: class S{constructor(){this.b="/api/v1"}go(){return this.c.get(this.b+"/items")}}`}, []string{"GET /api/v1/items"}},
		{"this.X set twice", []string{`a.js: class S{constructor(){this.b="/api/v1"}set(){this.b="/v2"}go(){return this.c.get(this.b+"/items")}}`}, nil},
		{"another class's field", []string{`a.js: class A{b="/api"}class B{go(){return this.c.get(this.b+"/items")}}`}, nil},
		{"a field from a constructor's argument", []string{`a.js: class S{constructor(h){this.b=h.s+"/api/Users"}go(){return this.c.get(this.b+"/x")}}`}, nil},

		// expressions
		{"a template", []string{`a.js: const b="/api";fetch(` + "`${b}/items/${id}`" + `)`}, []string{"GET /api/items/{x}"}},
		{"a template that starts unknown", []string{`a.js: fetch(` + "`${x}/items/list`" + `)`}, nil},
		{"replace keeps the placeholder", []string{`a.js: const r={G:"api/v/<id>"},b="w/";const u=b+r.G.replace("<id>",n)`}, []string{"w/api/v/{x}"}},
		{"a value a build left unset", []string{`a.js: const b=void 0||"/api";fetch(b+"/x/y")`}, []string{"GET /api/x/y"}},
		{"an environment variable's default", []string{`a.js: const b=process.env.REACT_APP_API||"/api";fetch(b+"/x/y")`}, []string{"GET /api/x/y"}},
		{"another value or a default", []string{`a.js: const b=cfg.x||"/api";fetch(b+"/x/y")`}, nil},
		{"both sides of a condition", []string{`a.js: const b=p?"/api":"http://localhost:3000/api";fetch(b+"/x/y")`}, []string{"GET /api/x/y", "GET http://localhost:3000/api/x/y"}},
		{"a host and then a path", []string{`a.js: const p="/v1";fetch(location.origin+p+"/users")`}, []string{"GET /v1/users"}},
		// a host read at run time: the route is partial (TestResolve_Partial)
		{"a host and two slashes is a host", []string{`a.js: const p="/v1";fetch(proto+"//"+host+p+"/users")`}, nil},
		{"concat, as a compiler writes a template", []string{`a.js: var r="/api";x.get("".concat(r,"/tags"))`}, []string{"GET /api/tags"}},
		{"concat alone, given to a call", []string{`a.js: var i={e:"/api"};var n=Object(d.a)("".concat(i.e,"/tags"),O.a)`}, []string{"/api/tags"}},
		{"a name's concat", []string{`a.js: var r="/api";x.get(r.concat("/tags/",id))`}, []string{"GET /api/tags/{x}"}},
		{"a method named as a keyword", []string{`a.js: const B="/api";h.delete(B+"/x/y");h.in(B+"/z/w")`}, []string{"/api/z/w", "DELETE /api/x/y"}},
		{"a name defined by itself", []string{`a.js: var a=b+"/x",b=a+"/y";fetch(a+"/z")`}, nil},
		{"escapes in a string", []string{`a.js: const b="\/api/v1";fetch(b+"/x")`}, []string{"GET /api/v1/x"}},
		{"what comments and regular expressions hold", []string{`a.js: const b="/api";// "/nope" + b` + "\n" + `var r=/["'\/]+/g,d=a/2/3;fetch(b+"/x/y")`}, []string{"GET /api/x/y"}},

		// shapes
		{"a step up", []string{`a.js: const b="/api";fetch(b+"/../etc/x")`}, nil},
		{"a word with no slash", []string{`a.js: const p="mat-tooltip";x(p+"-panel")`}, nil},
		{"an unknown stuck to the end could be more path", []string{`a.js: const b="/rest/user";fetch(b+"/whoami"+q)`}, nil},
		{"an unknown after a query mark", []string{`a.js: const b="/rest/user";fetch(b+"/whoami?"+q)`}, []string{"GET /rest/user/whoami"}},
		{"only an unknown", []string{`a.js: const b="/";fetch(b+x)`}, nil},
		{"a base and an unknown record", []string{`a.js: const b="/snippets";fetch(b+"/"+id)`}, []string{"GET /snippets/{x}"}},
		{"another origin", []string{`a.js: const b="https://api.example.com/v1";fetch(b+"/users")`}, []string{"GET https://api.example.com/v1/users"}},
		{"an unknown host", []string{`a.js: const b="https://"+h+"/v1";fetch(b+"/users")`}, nil},

		// methods
		{"post", []string{`a.js: const b="/api";h.post(b+"/x/y",d)`}, []string{"POST /api/x/y"}},
		{"fetch with a method", []string{`a.js: const b="/api";fetch(b+"/x/y",{method:"PUT",body:d})`}, []string{"PUT /api/x/y"}},
		{"fetch with a method not written", []string{`a.js: const b="/api";fetch(b+"/x/y",{method:m})`}, []string{"/api/x/y"}},
		{"open", []string{`a.js: const b="/api";x.open("DELETE",b+"/x/y")`}, []string{"DELETE /api/x/y"}},
		{"an object with url and type", []string{`a.js: const b="/api";$.ajax({type:"POST",url:b+"/x/y"})`}, []string{"POST /api/x/y"}},
		{"through a name first", []string{`a.js: const b="/api";const u=b+"/x/y";h(u)`}, []string{"/api/x/y"}},
		{"through a name first, then sent", []string{`a.js: const b="/api";const u=b+"/x/y";fetch(u)`}, []string{"GET /api/x/y"}},

		// functions that send what their callers pass
		{"an object's methods", []string{`a.js: var l="https://api.example/api",u=sa,d={get:function(e){return u.get(""+l+e).then(c)},post:function(e,t){return u.post(""+l+e,t)}},h={current:function(){return d.get("/user")},login:function(e,t){return d.post("/users/login",{e,t})},art:function(s){return d.get("/articles/"+s+"/comments")}}`}, []string{"GET https://api.example/api/articles/{x}/comments", "GET https://api.example/api/user", "POST https://api.example/api/users/login"}},
		{"a function and an arrow", []string{`a.js: const B="/api";function req(p){return fetch(B+p)}const post=(p,b)=>fetch(B+p,{method:"POST",body:b});req("/tags");post("/users",x)`}, []string{"GET /api/tags", "POST /api/users"}},
		{"through another function", []string{`a.js: const B="/api";function req(m,p){return fetch(B+p,{method:m})}function get(p){return req("GET",p)}get("/tags")`}, []string{"GET /api/tags"}},
		{"a class's base read in a template", []string{"a.js: const j={h:`.`};class f{hs=j.h;host=this.hs+`/api/Feedbacks`;del(a){return this.http.delete(`${this.host}/${a}`)}}"}, []string{"DELETE /api/Feedbacks/{x}"}},
		{"a parameter in the query", []string{"a.js: class S{hs=`.`;search(t){return this.http.get(`${this.hs}/rest/products/search?q=${t}`)}}"}, []string{"GET /rest/products/search"}},
		{"a class's method", []string{`a.js: class Api{base="/api";request(p){return this.http.get(this.base+p)}tags(){return this.request("/tags")}}`}, []string{"GET /api/tags"}},
		{"a parameter's own name, bound again inside", []string{`a.js: const B="/api";function req(p){p=x();return fetch(B+p)}req("/tags")`}, nil},
		{"a call with an argument not known", []string{`a.js: const B="/api";function req(p){return fetch(B+p)}req(q)`}, nil},
		{"a function never called", []string{`a.js: const B="/api";function req(p){return fetch(B+p)}`}, nil},
		{"a function never called, its parameter a record", []string{`a.js: function user(id){return fetch("/api/users/"+id)}`}, []string{"GET /api/users/{x}"}},
		{"two parameters and a local", []string{"a.js: const API=\"/api\";const S={get(r,s){const p=s?`${r}/${s}`:r;return fetch(`${API}/${p}`)}};S.get(\"articles\",slug);S.get(\"tags\")"}, []string{"GET /api/articles", "GET /api/articles/{x}", "GET /api/tags"}},
		{"a parameter's default", []string{"a.js: const API=\"/api\";const S={get(r,s=\"\"){return fetch(`${API}/${r}${s?`/${s}`:``}`)}};S.get(\"tags\");S.get(\"profiles\",name)"}, []string{"GET /api/profiles", "GET /api/profiles/{x}", "GET /api/tags"}},
		{"a condition known", []string{`a.js: const B="/api",F="";h.get(B+(F?"/a":"/bb"))`}, []string{"GET /api/bb"}},
		{"a long expression in parentheses is no operand", []string{"a.js: const B=\"/api\";h.get(B+(c?\"/aa\":\"/bb\"+" + strings.Repeat("q+", 80) + "\"\"))"}, nil},
		{"a choice in parentheses", []string{`a.js: const B="/api";h.get(B+"/articles"+(t.type==="feed"?"/feed":""))`}, []string{"GET /api/articles", "GET /api/articles/feed"}},
		{"a member no call gave, and what follows ||", []string{"a.js: function req({path:p,base:b}){return fetch((b||\"/api\")+p)}req({path:\"/tags\"})"}, []string{"GET /api/tags"}},
		{"a default that is a base", []string{"a.js: function req(p,base=\"/api\"){return fetch(base+p)}req(\"/tags\")"}, []string{"GET /api/tags"}},
		{"undefined where the host is", []string{"a.js: function f(h){return fetch(\"https://\"+h+\"/api/items\")}f()"}, nil},
		{"a choice handed on, and a method in a named object", []string{"a.js: const Es=`/api`;async function Ds(e,t,n){let a={method:e,headers:{}};return fetch(`${Es}/${t}`,a)}const Z={get(e,t=``){return Ds(`GET`,t?`${e}/${t}`:e)},del(e){return Ds(`DELETE`,e)}};Z.get(`tags`);Z.get(`profiles`,u);Z.del(`articles/`+s)"}, []string{"DELETE /api/articles/{x}", "GET /api/profiles", "GET /api/profiles/{x}", "GET /api/tags"}},
		{"what a wrapper of the whole script holds", []string{`a.js: (self.w=self.w||[]).push([[1],{x:function(e,t,n){const B="/api";h.get(B+"/tags")}}])`}, []string{"GET /api/tags"}},
		{"a function imported", []string{`a.js: const B="/api";export function req(p){return fetch(B+p)}`, `b.js: import{req as r}from"./a.js";r("/tags")`}, []string{"GET /api/tags"}},

		{"a parameter taken apart", []string{"a.js: const B=`/api`;function req({path:p,method:m}){return fetch(B+p,{method:m})}req({path:`/tags`,method:`GET`});req({path:`/users`,method:`POST`})"}, []string{"GET /api/tags", "POST /api/users"}},
		{"a generated client", []string{"a.js: var Ys=class{baseUrl=`https://api.example/api`;customFetch=(...e)=>fetch(...e);request=async({body:e,path:n,query:i,baseUrl:o,...c})=>{let d=i&&q(i);return this.customFetch(`${o||this.baseUrl||``}${n}${d?`?${d}`:``}`,{...c,body:e}).then(r=>r)}},Xs=new class extends Ys{articles={get:(e,t={})=>this.request({path:`/articles/${e}`,method:`GET`,...t}),del:(e,t={})=>this.request({path:`/articles/${e}`,method:`DELETE`,...t})};tags={all:(e={})=>this.request({path:`/tags`,method:`GET`,...e})}}"}, []string{"DELETE https://api.example/api/articles/{x}", "GET https://api.example/api/articles/{x}", "GET https://api.example/api/tags"}},
		{"a base the call gives", []string{"a.js: var Ys=class{baseUrl=`/api`;request=({path:n,baseUrl:o})=>fetch(`${o||this.baseUrl}${n}`)},Xs=new class extends Ys{a=()=>this.request({path:`/tags`,baseUrl:`/v2`})}"}, []string{"GET /v2/tags"}},
		{"a method the class does not have", []string{"a.js: class A{b(){return this.request({path:`/tags`})}}"}, nil},
		{"two classes of one name", []string{"a.js: class P{request({path:n}){return fetch(`/a${n}`)}}class P{request({path:n}){return fetch(`/b${n}`)}}class C extends P{t(){return this.request({path:`/tags`})}}"}, nil},

		// clients with a base
		{"a client's default base", []string{`a.js: import a from"./ax.js";a.defaults.baseURL="https://api.example/api/";a.post("users/login",d);a.get("tags")`, `ax.js: const c={};export default c`}, []string{"GET https://api.example/api/tags", "POST https://api.example/api/users/login"}},
		{"a client's default base through webpack", []string{`a.js: x({1:(e,t,n)=>{var d=n(2);d.a.defaults.baseURL="/api/";d.a.get("tags")},3:(e,t,n)=>{var o=n(2);o.a.delete("articles/"+s)}})`}, []string{"DELETE /api/articles/{x}", "GET /api/tags"}},
		{"a client's default base through webpack's interop", []string{`a.js: x({1:(e,t,n)=>{var l=n(9),d=n.n(l);d.a.defaults.baseURL="/api/"},3:(e,t,n)=>{var c=n(9),o=n.n(c);o.a.post("users/login",b)}})`}, []string{"POST /api/users/login"}},
		{"webpack's interop and a module's default, one client", []string{`a.js: x({1:(e,t,n)=>{var l=n(9),d=n.n(l);d.a.defaults.baseURL="/api/"},3:(e,t,n)=>{var c=n(9);c.default.get("tags")}})`}, []string{"GET /api/tags"}},
		{"an instance", []string{`a.js: const api=axios.create({baseURL:"/api/v1",timeout:5});api.get("/users");api.post("orders",o)`}, []string{"GET /api/v1/users", "POST /api/v1/orders"}},
		{"an instance in a class's field", []string{`a.js: class S{c=ky.create({prefixUrl:"/api"});all(){return this.c.get("items")}}`}, []string{"GET /api/items"}},
		{"a config object", []string{`a.js: const api=axios.create({baseURL:"/api"});api({url:"/users",method:"post"});api.request({url:"/tags",method:"GET"})`}, []string{"GET /api/tags", "POST /api/users"}},
		{"a whole address keeps its own", []string{`a.js: const api=axios.create({baseURL:"/api"});api.get("https://other.example/v1/items")`}, []string{"GET https://other.example/v1/items"}},
		{"a global client a page shares", []string{`a.js: axios.defaults.baseURL="/api/";`, `b.js: axios.get("users/list")`}, []string{"GET /api/users/list"}},
		{"a global client's name bound in the script that sends", []string{`a.js: axios.defaults.baseURL="/api/";`, `b.js: const axios=other();axios.get("users/list")`}, nil},
		// clients as each library writes them
		{"a client given a prefix", []string{`a.js: const a=ky.create({prefix:"/api/v1"});a.get("items");a.patch("items/"+id)`}, []string{"GET /api/v1/items", "PATCH /api/v1/items/{x}"}},
		{"a prefix in no call", []string{`a.js: const o={prefix:"/api/v1"};o.get("items")`}, nil},
		{"a client called itself", []string{"a.js: const a=o.create({baseURL:\"/api\"});a(\"/orders\");a(`/orders/${e}`,{method:\"DELETE\"})"}, []string{"DELETE /api/orders/{x}", "GET /api/orders"}},
		{"a function called that is no client", []string{`a.js: const a=f();a("/orders")`}, nil},
		{"a base in the options", []string{`a.js: o("/carts",{baseURL:"/api",method:"POST"})`}, []string{"POST /api/carts"}},
		// request addresses written out
		{"a template sent with its method", []string{"a.js: fetch(`/api/x/${e.id}`,{method:`DELETE`})"}, []string{"DELETE /api/x/{x}"}},
		{"what cannot be read is one value", []string{`a.js: fetch("/api/users/"+encodeURIComponent(e)+"/roles");fetch("/api/teams/"+e.trim()+"/roles",{method:"PUT"});fetch("/api/orgs/"+a[0]+"/roles")`}, []string{"GET /api/orgs/{x}/roles", "GET /api/users/{x}/roles", "PUT /api/teams/{x}/roles"}},
		{"a relative URL sent with no base", []string{`a.js: fetch("users/list")`}, nil},
		{"a URL left after a base not known", []string{`a.js: fetch(e.h+"/rest/x")`}, nil},
		{"a URL sent through a function of the scripts", []string{"a.js: const R=\"/api\";const q={get:u=>fetch(`${R}${u}`)};q.get(\"/user\")"}, []string{"GET /api/user"}},
		{
			"a function taken from a hook given no base",
			[]string{"a.js: Gm=`api/admin/banners`,Km=()=>{let{makeRequest:t,createRequest:n}=W({propagateErrors:!0}),i=async e=>{let r=n(Gm,{method:`POST`,body:JSON.stringify(e)},`addBanner`);return t(r)},o=async e=>{let r=n(`api/admin/banners/${e}`,{method:`DELETE`});return t(r)}}"},
			[]string{"DELETE api/admin/banners/{x}", "POST api/admin/banners"},
		},
		{"a client given a base not read", []string{"a.js: const c=x.create({baseURL:cfg.api});c.get(`/users/${id}`)"}, nil},
		{"a client given options that name a base not read", []string{"a.js: const o={baseURL:cfg.api},c=x.create(o);c.get(`/users/${id}`)"}, nil},
		{"one of two clients with bases not read", []string{"a.js: const c=q?x.create({baseURL:a.b}):x.create({baseURL:a.c});c.delete(`/users/${id}`)"}, nil},
		// values that are no address, whatever they read like
		{"a header's value", []string{"a.js: const v=`1.22.0`;C.set(`User-Agent`,`axios/`+v,!1);h.setRequestHeader(`X-Client`,`web/`+v)"}, nil},
		{"a value set on something other than a header", []string{"a.js: const v=`1.22`;p.set(`page`,`/docs/`+v)"}, []string{"/docs/1.22"}},
		{"a value in headers", []string{"a.js: const v=`1.2`;fetch(`/api/x`,{headers:{\"X-Version\":`web/`+v}})"}, []string{"GET /api/x"}},
		{"an action's type", []string{"a.js: const p=`users`;d({type:p+`/loaded`,payload:1})"}, nil},
		{"a type beside an address", []string{"a.js: const B=`/api`;$.ajax({url:B+`/x/y`,type:`PUT`})"}, []string{"PUT /api/x/y"}},
		{"a value compared", []string{"a.js: const p=`users`;if(t===p+`/loaded`)go();switch(t){case p+`/done`:go()}"}, nil},
		{"a computed key", []string{"a.js: const p=`users`;const m={[p+`/loaded`]:f}"}, nil},
		{"a URL sent through a client set up with options not read", []string{`a.js: const c=f({...o});c.get("/users")`}, nil},
		{"a path built for a client set up in a way not read", []string{"a.js: const c=f({...o});c.get(`/users/${id}`)"}, nil},
		{"a client exported under another name, through webpack's list", []string{`a.js: (()=>{var e={393(e,t,n){const r=n(493).A.create({baseURL:"/api/exp"});const o=r;n.d(t,["A",0,o])}};const t={};function n(r){var o=t[r];if(void 0!==o)return o.exports;var i=t[r]={exports:{}};return e[r](i,i.exports,n),i.exports}var o=n(393);const i=()=>o.A.get("/users")})()`}, []string{"GET /api/exp/users"}},
		{"a request's result is no client", []string{`a.js: const i=a.get("/users/list");i.get("/x/y")`}, []string{"GET /users/list"}},
		{"a function is no client", []string{`a.js: const i=()=>o.get("/users/list");i("/teams/list")`}, []string{"GET /users/list"}},
		{"a URL sent through a library's object", []string{`a.js: import a from "./ax.js";a.post("/users/login",d)`, `ax.js: export default x`}, []string{"POST /users/login"}},
		{"a variable a build wrote into an object", []string{`a.js: const B={NODE_ENV:"production",API_URL:"https://api.x.test"}.API_URL;fetch(B+"/users/"+id)`}, []string{"GET https://api.x.test/users/{x}"}},
		{"a variable a build did not give", []string{`a.js: const B={NODE_ENV:"production"}.API_URL||"/api/env";fetch(B+"/widgets")`}, []string{"GET /api/env/widgets"}},
		{"an object that spreads cannot say what it lacks", []string{`a.js: const B={...o,NODE_ENV:"production"}.API_URL||"/api/env";fetch(B+"/widgets")`}, nil},
		{"markup is no route", []string{"a.js: const B=\"/web\";el.innerHTML=B+\"/</button>\";x(B+\"/<!--slot-->\")"}, nil},
		{"a placeholder in angle brackets is a route", []string{`a.js: const B="/api";fetch(B+"/users/<id>")`}, []string{"GET /api/users/{x}"}},
		// a file a request fetches keeps the request: the record it names, as
		// {x} where the extension is an image's or a document's
		{"a file fetched by a name built keeps its request", []string{"a.js: const C=\"/img\";fetch(C+\"/ratings/\"+n+\".png\");fetch(C+\"/ratings/\"+n+\".json\");axios.get(`/api/invoices/${id}.pdf`,{responseType:\"blob\"})"}, []string{"GET /api/invoices/{x}", "GET /img/ratings/{x}", "GET /img/ratings/{x}.json"}},
		// options a wrapper defaults and then sets the method on: the method
		// it sets, or the fallback it writes where the call sets none; a
		// write that cannot be read leaves the method unknown
		{"options whose method the wrapper sets", []string{`a.js: function a(u,o){o=o||{};o.method="POST";return fetch(u,o)}function b(u,o){o??={};Object.assign(o,{method:"PUT"});return fetch(u,o)}function c(u,o){if(!o)o={};o.method=o.method||"DELETE";return fetch(u,o)}function d(u,o){o.method="POST";return fetch(u,o)}a("/api/a/list",{headers:{}});a("/api/b/list");b("/api/c/list",{body:"x"});c("/api/d/list",{credentials:"include"});c("/api/e/list",{method:"PATCH"});d("/api/f/list",{})`}, []string{"DELETE /api/d/list", "PATCH /api/e/list", "POST /api/a/list", "POST /api/b/list", "POST /api/f/list", "PUT /api/c/list"}},
		{"options whose method is set where it cannot be read", []string{`a.js: function a(u,o){o.method=pick();return fetch(u,o)}function b(u,o){Object.assign(o,extra);return fetch(u,o)}function c(u,o){Object.assign(o,{headers:{}});return fetch(u,o)}a("/api/a/list",{method:"PUT"});a("/api/z/list");b("/api/b/list",{method:"PUT"});c("/api/c/list",{method:"PATCH"})`}, []string{"/api/a/list", "/api/b/list", "/api/z/list", "PATCH /api/c/list"}},
		{"an API definition made through a bundle's call form, its endpoints chained", []string{"a.js: let i=(0,r.xP)({reducerPath:`legacyAPI`,baseQuery:(0,n.W)({baseURL:`/api`}),endpoints:()=>({})}).enhanceEndpoints({addTagTypes:[`a`]}).injectEndpoints({endpoints:e=>({listRoles:e.query({query:e=>({url:`/access-control/roles`})}),deleteRole:e.mutation({query:e=>({url:`/access-control/roles/${e.uid}`,method:`DELETE`})})})})"}, []string{"DELETE /api/access-control/roles/{x}", "GET /api/access-control/roles"}},
		// object members as JavaScript reads them: the last of one name, a
		// computed key written as a string, an accessor not read
		{"a computed key written as a string, last", []string{`a.js: const N="/api";const q={b:N,["b"]:"/y"};fetch(q.b+"/orders/list")`}, []string{"GET /y/orders/list"}},
		{"a member after a computed key", []string{`a.js: const N="/api";const o={["b"]:"/x",b:N};fetch(o.b+"/users/list")`}, []string{"GET /api/users/list"}},
		{"a string member after a computed key", []string{`a.js: const o={b:"/x",["b"]:"/y"};fetch(o.b+"/users/list")`}, []string{"GET /y/users/list"}},
		{"a computed key of a name's value, last", []string{`a.js: const N="/api",M="/v2";const q={b:N,["b"]:M};fetch(q.b+"/orders/list")`}, []string{"GET /v2/orders/list"}},
		{"an accessor after a string member", []string{`a.js: const o={b:"/x",get b(){return window.X}};fetch(o.b+"/users/list")`}, nil},
		{"an accessor of a member", []string{`a.js: const N="/api";const o={b:N,set b(v){window.X=v}};fetch(o.b+"/users/list")`}, nil},
		{"a key worked out at run time", []string{`a.js: const k=g();const w={b:"/x",[k]:"/z"};fetch(w.b+"/items/list")`}, nil},
		// what a call leaves out, and what it spreads
		{"a helper's default, the argument left out", []string{"a.js: const u=(p,v=\"v1\")=>`/api/${v}${p}`;fetch(u(\"/users/list\"));fetch(u(\"/orders/list\",\"v2\"))"}, []string{"GET /api/v1/users/list", "GET /api/v2/orders/list"}},
		{"arguments a helper joins", []string{`a.js: const j=(...p)=>["/api",...p].join("/");fetch(j("users","list"));fetch(j("orders","list"))`}, []string{"GET /api/orders/list", "GET /api/users/list"}},
		// a query appended to a name keeps the path it holds
		{"a query appended", []string{"a.js: function g(q){let u=\"/api/items/list\";q&&(u+=`?${q}`);return fetch(u)}g(x)"}, []string{"GET /api/items/list"}},
		{"a path appended", []string{`a.js: function g(q){let u="/api/items/list";q&&(u+="/"+q);return fetch(u)}g(x)`}, nil},
		{"a request described to a call", []string{"a.js: let r=`/api/pets/${id}`;send({path:r,method:`DELETE`})"}, []string{"DELETE /api/pets/{x}"}},
		{"a request described and returned, for code that may add a base", []string{"a.js: let r=`/api/pets/${id}`;return{path:r,method:`DELETE`}"}, nil},
		{"a router's path is no request", []string{`a.js: const B="/app";routes.push({path:B+"/settings",component:S})`}, []string{"/app/settings"}},
		{"a request object given to a verb", []string{"a.js: const B=\"/api\";c.get({url:B+`/pets/${id}`,...o});c.post({url:B+`/pets`})"}, []string{"GET /api/pets/{x}", "POST /api/pets"}},
		// an object that describes a request is a call's first argument
		{"an address in a request's body", []string{`a.js: axios.post("/api/shorten",{url:"https://example.com/some/page"})`}, []string{"POST /api/shorten"}},
		{"an address in a body sent as JSON", []string{`a.js: fetch("/api/preview",{method:"POST",body:JSON.stringify({url:"/docs/intro/page"})})`}, []string{"POST /api/preview"}},
		{"a path and method in a request's body", []string{`a.js: x.post("/api/redirects",{path:"/old/page",method:"GET",target:"/new/page"})`}, []string{"POST /api/redirects"}},
		{"an address handed to a call of another kind", []string{`a.js: uni.navigateTo({url:"/pages/login/login"});navigator.share({url:"/posts/one/two"});window.postMessage({type:"a",url:"/q/r/s"},"*")`}, nil},
		{"a request described inside a request's body", []string{`a.js: fetch("/api/preview",{method:"POST",body:encode({url:"/docs/a/b",method:"GET"})})`}, []string{"POST /api/preview"}},
		{"requests made in an array", []string{`a.js: Promise.all([send({url:"/api/a/b",method:"GET"}),send({url:"/api/c/d",method:"POST"})])`}, []string{"GET /api/a/b", "POST /api/c/d"}},
		{"a method named for a request", []string{`a.js: wx.request({url:"/api/items/list"});this.$api.sendRequest({url:"/api/items/more"})`}, []string{"/api/items/list", "/api/items/more"}},
		{"a request object returned from an arrow in an object", []string{"a.js: const P={remove:e=>Tw({url:`/accounts/${e}`,method:\"delete\"})}"}, []string{"DELETE /accounts/{x}"}},
		{"a request made as another call's later argument", []string{`a.js: function* g(){return e.abrupt("return",request({url:"/api/users/list",method:"post",data:t}))}`, `b.js: $.when($.ajax({url:"/api/a/b"}),$.ajax({url:"/api/c/d"}))`, `c.js: async function h(){commit("SET",await request({url:"/api/e/f",method:"get"}))}`}, []string{"GET /api/a/b", "GET /api/c/d", "GET /api/e/f", "POST /api/users/list"}},
		{"a request described in a verb's later argument", []string{`a.js: api.post("/api/shorten",wrap({url:"/q/r/s"}))`}, []string{"POST /api/shorten"}},
		{"a request object given to a minified or interop name", []string{`a.js: function a(e){return(0,r.A)({url:"/api/user/info",params:e})}function b(){return(0,_request.default)({url:"/api/user/more"})}function c(){return r.A({url:"/api/user/list"})}function d(){return r.default({url:"/api/user/edit",method:"post"})}`}, []string{"/api/user/info", "/api/user/list", "/api/user/more", "POST /api/user/edit"}},
		{"a request object given to a short word", []string{`a.js: router.go({url:"/pages/a/b"});x.to({url:"/pages/c/d"})`}, nil},
		{"a transfer or a socket named for itself", []string{`a.js: wx.uploadFile({url:"/api/upload/file"});uni.downloadFile({url:"/api/files/one"});wx.connectSocket({url:"wss://h.example.com/ws/chat"})`}, []string{"/api/files/one", "/api/upload/file", "wss://h.example.com/ws/chat"}},
		{"the setup of requests to come", []string{`a.js: $.ajaxSetup({url:"/api/setup/x"});api.setConfig({url:"/api/setup/y"});x.setDefaults({url:"/api/setup/z"})`}, nil},
		{"a request made in a callback a request is given", []string{`a.js: api.post("/api/a/b",{onDone:e=>send({url:"/api/c/d",method:"GET"})})`}, []string{"GET /api/c/d", "POST /api/a/b"}},
		{"a request object in a block", []string{`a.js: if(a){axios({url:"/api/items/list",method:"post"})}else{axios({url:"/api/items/other",method:"put"})}`}, []string{"POST /api/items/list", "PUT /api/items/other"}},
		{"a request object of an imported function", []string{`a.js: (0,r.request)({url:"/api/items/list"});(0,r.navigateTo)({url:"/pages/a/b"})`}, []string{"/api/items/list"}},
		{"a form's action and method", []string{`a.js: jsx(Form,{method:"post",action:"/projects/new"});h("form",{action:"/api/subscribe",method:"POST"})`}, []string{"POST /api/subscribe", "POST /projects/new"}},
		{"an action alone is no form", []string{`a.js: dispatch({type:"go",action:"/projects/new"})`}, nil},
		{"a form in markup", []string{"a.js: el.innerHTML=`<form class=\"x\" method=\"post\" action=\"/api/sk/newsletter\"><input></form><form action='/search'></form>`"}, []string{"GET /search", "POST /api/sk/newsletter"}},
		{"markup with no form", []string{"a.js: el.innerHTML=`<a href=\"/api/x/y\" action=\"/z/w\">`"}, nil},
		{"a form's attributes listed flat", []string{`a.js: const c=[["method","post","action","/api/ng/legacy"],["action","/api/ng/other"]]`}, []string{"POST /api/ng/legacy"}},
		{"a placeholder filled in place", []string{"a.js: function d(p){let r=`/api/pets/{petId}`;r=r.replace(`{petId}`,encodeURIComponent(String(p.petId)));return send({path:r,method:`DELETE`})}"}, []string{"DELETE /api/pets/{x}"}},
		{"a name given a value of another kind", []string{"a.js: function d(p){let r=`/api/pets/{petId}`;r=q.replace(`{petId}`,p);return{path:r,method:`DELETE`}}"}, nil},
		{"a rewrite under a guard", []string{"a.js: const I=(e,t)=>e.url.startsWith(\"http\")||e.url.startsWith(\"/\")?t(e):t(e.clone({url:`/api/ng/${e.url}`}));class S{list(){return this.http.get(\"/api/ng/users\")}orders(){return this.http.get(\"orders\")}cancel(n){return this.http.put(`orders/${n}/cancel`,{})}}"}, []string{"GET /api/ng/orders", "GET /api/ng/users", "PUT /api/ng/orders/{x}/cancel"}},
		{"a base an interceptor sets", []string{`a.js: const A=x.create();A.interceptors.request.use(e=>(e.baseURL="/api/icpt",e));A.get("/profile");A.patch("/profile",d)`}, []string{"GET /api/icpt/profile", "PATCH /api/icpt/profile"}},
		{"an interceptor that sets no base", []string{`a.js: const A=x.create();A.interceptors.request.use(e=>(e.headers.a="b",e));A.get("/profile/me")`}, []string{"GET /profile/me"}},
		{"a WebSocket on the page's own host", []string{"a.js: const Y=(location.protocol===`https:`?`wss://`:`ws://`)+location.host;new WebSocket(`${Y}/ws/chat`);fetch(window.location.origin+`/api/ping`)"}, []string{"GET /api/ping", "GET /ws/chat"}},
		{"another host is not the page's", []string{"a.js: new WebSocket(`wss://`+cfg.host+`/ws/chat`)"}, nil},
		{"what a function builds an address with", []string{"a.js: const h=()=>`/api/f/pets`,g=i=>`/api/f/pets/${i}`;function k(){return \"/api/f/stats\"}fetch(h(),{method:`GET`});fetch(g(id),{...o,method:\"DELETE\"});fetch(k())"}, []string{"DELETE /api/f/pets/{x}", "GET /api/f/pets", "GET /api/f/stats"}},
		{"a function that does more than return", []string{"a.js: const h=()=>{log();return `/api/f/pets`};fetch(h())"}, nil},
		{"a request through a function of the scripts, told its method", []string{`a.js: const R="/api";function api(u,o){return fetch(R+u,o)}api("/user/me",{method:"POST"})`}, []string{"POST /api/user/me"}},
		{"a request through an arrow of the scripts, told its method", []string{`a.js: const R="/api",api=(u,o)=>fetch(R+u,o);api("/user/me",{method:"POST"})`}, []string{"POST /api/user/me"}},
		{"a function that makes a client is no client", []string{`a.js: const i=()=>w("/api/x");i.get("/teams/list")`}, []string{"GET /teams/list"}},
		{"a host that only ends with the page's", []string{"a.js: new WebSocket(`wss://feed.`+location.host+`/ws/live`)"}, nil},
		{"a file a page loads is no route", []string{`a.js: const C="/img";fetch(C+"/brand/logo.png")`}, nil},
		{"options with no base", []string{`a.js: o("/carts",{method:"POST"})`}, []string{"POST /carts"}},
		{"any call told its method", []string{`a.js: const B="/api";request(B+"/a",{method:"PUT"})`}, []string{"PUT /api/a"}},
		{"a method that is no method", []string{`a.js: const B="/api";request(B+"/a",{method:"FOO"})`}, []string{"/api/a"}},
		{"a client made from an address", []string{`a.js: const w=wretch("/api");w.get("/posts");w.url("/posts/"+e).delete()`}, []string{"DELETE /api/posts/{x}", "GET /api/posts"}},
		{"a string split by a slash is no client", []string{`a.js: const r=n.path.split("/");r("next")`}, nil},
		{"a file is no client", []string{`a.js: const x=f("/logo.svg");x.get("/a/"+id)`}, nil},
		{"a function given is no address", []string{"a.js: const a=g(()=>x?y:`/api/me`);a.get(`/x/`+e)"}, nil},
		{"a client a bundle's own function makes", []string{`a.js: const c=function(){return{create:k}}().create({baseURL:"/api"});c.get("/users")`}, []string{"GET /api/users"}},
		{"one of two clients", []string{`a.js: const c=q?a.create({baseURL:"/a"}):b.create({baseURL:"/b"});c.get("/users")`}, nil},
		{"a typed client's methods", []string{`a.js: const c=createClient({baseUrl:"https://x.test/v1"});c.GET("/posts/{id}",{params:{path:{id:e}}});c.POST("/posts")`}, []string{"GET https://x.test/v1/posts/{x}", "POST https://x.test/v1/posts"}},
		{"what a browser sends", []string{`a.js: const B="/api";new EventSource(B+"/events");navigator.sendBeacon(B+"/track",d);$.getJSON(B+"/prefs")`}, []string{"GET /api/events", "GET /api/prefs", "POST /api/track"}},
		{"a WebSocket", []string{"a.js: const W=`wss://rt.example.com`;new WebSocket(W+`/v2/stream?token=`+t);new WebSocket(`ws://`+location.host+`/live`)"}, []string{"GET /live", "GET wss://rt.example.com/v2/stream"}},
		{"an event source not made", []string{`a.js: const B="/api";EventSource(B+"/events")`}, []string{"/api/events"}},
		{"a default a wrapper's options give", []string{`a.js: const J="/api";async function K(e,{method:t="GET",body:n}={}){return fetch(J+e,{method:t,body:n})}K("/projects");K("/projects",{method:"POST"})`}, []string{"GET /api/projects", "POST /api/projects"}},
		{"a default written short", []string{`a.js: const J="/api";function K(e,{method="PUT"}={}){return fetch(J+e,{method})}K("/projects")`}, []string{"PUT /api/projects"}},
		{"no default for what is given", []string{`a.js: const J="/api";function K(e,{method:t="GET"}={}){return fetch(J+e,{method:t})}K("/projects",{method:m})`}, []string{"/api/projects"}},
		{"a method in a name of its own name", []string{`a.js: const B="/api",method=q();fetch(B+"/items",{method})`}, []string{"/api/items"}},
		{"a client set up twice", []string{`a.js: let api=axios.create({baseURL:"/api"});api=axios.create({baseURL:"/v2"});api.get("/users")`}, nil},
		{"a literal through a client with no base", []string{`a.js: const api=axios.create({timeout:5});api.get("/users")`}, []string{"GET /users"}},

		{"an interceptor that rewrites every address", []string{"a.js: var V=(e,n)=>{let t=e.clone({url:`https://api.example/api${e.url}`});return n(t)};class S{constructor(t){this.http=t}all(){return this.http.get(\"/tags\")}one(s){return this.http.get(`/articles/${s}`)}}"}, []string{"GET https://api.example/api/articles/{x}", "GET https://api.example/api/tags"}},
		{"two interceptors that rewrite", []string{"a.js: var V=(e,n)=>n(e.clone({url:`https://a.example/api${e.url}`}));var W=(e,n)=>n(e.clone({url:`https://b.example/api${e.url}`}));class S{all(){return this.http.get(\"/tags\")}}"}, nil},
		{"an interceptor and a client kept elsewhere", []string{"a.js: var V=(e,n)=>n(e.clone({url:`https://api.example/api${e.url}`}));api.http.get(\"/tags\")"}, nil},
		{"an interceptor and a client not on this", []string{"a.js: var V=(e,n)=>n(e.clone({url:`https://api.example/api${e.url}`}));h.get(\"/tags\")"}, nil},

		// modules
		{"an ES import", []string{`a.js: export const B="/api";`, `b.js: import{B as c}from"./a.js";fetch(c+"/users")`}, []string{"GET /api/users"}},
		{"an export list", []string{`a.js: const x={h:"."};export{x as E}`, `b.js: import{E as e}from"./a.js";fetch(e.h+"/rest/x")`}, []string{"GET /rest/x"}},
		{"a namespace", []string{`a.js: export const B="/api";`, `b.js: import*as n from"./a.js";fetch(n.B+"/users")`}, []string{"GET /api/users"}},
		{"a default", []string{`a.js: const B="/api";export default B;`, `b.js: import c from"./a.js";fetch(c+"/users")`}, []string{"GET /api/users"}},
		{"a re-export", []string{`a.js: export const B="/api";`, `m.js: export{B as C}from"./a.js";`, `b.js: import{C}from"./m.js";fetch(C+"/users")`}, []string{"GET /api/users"}},
		{"an importer changes it", []string{`a.js: const x={h:"/api"};export{x as E}`, `b.js: import{E as e}from"./a.js";e.h="/x"`, `c.js: import{E as e}from"./a.js";fetch(e.h+"/rest/x")`}, nil},
		{"an imported value given away", []string{`a.js: export const B="/api";`, `b.js: import{B}from"./a.js";g(B);fetch(B+"/users")`}, []string{"GET /api/users"}},
		{"an imported value a client's base", []string{`a.js: export const B="/api/v2";`, `b.js: import{B}from"./a.js";const h=axios.create({baseURL:B});h.delete(` + "`/users/${id}`" + `)`}, []string{"DELETE /api/v2/users/{x}"}},
		{"an imported object given away", []string{`a.js: export const c={b:"/api"};`, `b.js: import{c}from"./a.js";setup(c);fetch(c.b+"/users")`}, nil},
		{"a default object given away", []string{`a.js: export default {b:"/api"};`, `b.js: import c from"./a.js";setup(c);fetch(c.b+"/users")`}, nil},
		{"an object exported by another name given away", []string{`a.js: const o={b:"/api"};export const c=o;`, `b.js: import{c}from"./a.js";setup(c);fetch(c.b+"/users")`}, nil},
		{"an import bound again", []string{`a.js: export const B="/api";`, `b.js: import{B as c}from"./a.js";function f(c){fetch(c+"/users")}`}, nil},
		{"a module not read", []string{`b.js: import{B as c}from"./a.js";fetch(c+"/users")`}, nil},
		{"webpack modules", []string{`a.js: (self.w=self.w||[]).push([[1],{10:(e,t,n)=>{n.d(t,{A:()=>r});const r="/api"},20:(e,t,n)=>{var o=n(10);fetch(o.A+"/users")}}])`}, []string{"GET /api/users"}},
		{"webpack 4 modules", []string{`a.js: (window.w=window.w||[]).push([[1],{HPzk:function(e,t,n){"use strict";n.d(t,"e",(function(){return r}));var r="https://conduit.example/api"},abc1:function(e,t,n){var i=n("HPzk");x.get("".concat(i.e,"/tags"))}}])`}, []string{"GET https://conduit.example/api/tags"}},
		{"webpack 5's list of exports, a value", []string{`a.js: (self.w=self.w||[]).push([[1],{607(e,t,r){"use strict";r.d(t,["V",0,"https://api.example.com","n",0,"/api/v1"])},20(e,t,r){var u=r(607);const c=x.create({baseURL:u.n});c.get("/users")}}])`}, []string{"GET /api/v1/users"}},
		{"webpack 5's list of exports, getters", []string{`a.js: x({10:(e,t,r)=>{r.d(t,["A",()=>o,"B",0,"/v2"]);const o="/api"},20:(e,t,r)=>{var u=r(10);fetch(u.A+"/users");fetch(u.B+"/items")}})`}, []string{"GET /api/users", "GET /v2/items"}},
		{"webpack 5's list of exports, a member of a value", []string{`a.js: x({10:(e,t,r)=>{r.d(t,["A",0,"/api"])},20:(e,t,r)=>{var u=r(10);fetch(u.A.b+"/users")}})`}, nil},
		{"webpack 5's list of exports, not a list of names", []string{`a.js: x({10:(e,t,r)=>{r.d(t,[k,0,"/api"])},20:(e,t,r)=>{var u=r(10);fetch(u.k+"/users")}})`}, nil},
		{"a method named by a reserved word is a scope", []string{`a.js: const r=x;const A={delete(e,t){const r=this;return r}};var u=r;fetch("/api/"+u.y)`}, []string{"GET /api/{x}"}},
		{"the runtime's require outside the modules, past a method named delete", []string{`a.js: (()=>{var e={607(e,t,r){r.d(t,["n",0,"/api/v1"])}};const t={};function r(n){const o=t[n];if(void 0!==o)return o.exports;const i=t[n]={exports:{}};return e[n](i,i.exports,r),i.exports}(()=>{class M{delete(e,t){const r=this;return r}}var u=r(607);fetch(u.n+"/users")})()})()`}, []string{"GET /api/v1/users"}},
		{"a require-like call outside a runtime", []string{`a.js: x({607(e,t,r){r.d(t,["n",0,"/api/v1"])}});function r(n){return n}var u=r(607);fetch(u.n+"/users")`}, nil},
		{"webpack 3 modules in an array", []string{`a.js: !function(e){}([function(e,t,n){t.a="x"},function(e,t,n){"use strict";n.d(t,"a",function(){return r});var r="/api"},function(e,t,n){var o=n(1);x.get(o.a+"/tags")}])`}, []string{"GET /api/tags"}},
		{"webpack modules across chunks", []string{`a.js: (self.w=self.w||[]).push([[1],{10:function(e,t,n){"use strict";n.d(t,{A:function(){return r}});var r="/api"}}])`, `b.js: (self.w=self.w||[]).push([[2],{20:(e,t,n)=>{var o=n(10);fetch((0,o.A)+"/users")}}])`}, []string{"GET /api/users"}},
		{"each webpack module its own scope", []string{`a.js: x({10:(e,t,n)=>{const a="/xx"},20:(e,t,n)=>{const a="/yy";fetch(a+"/zz")}})`}, []string{"GET /yy/zz"}},
		{"a webpack id two builds share", []string{`a.js: x({10:(e,t,n)=>{n.d(t,{A:()=>r});const r="/api"}})`, `b.js: x({10:(e,t,n)=>{n.d(t,{A:()=>r});const r="/other"},20:(e,t,n)=>{var o=n(10);fetch(o.A+"/users")}})`}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _ := run(t, c.scripts...)
			if !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestResolve_Fragments separates route fragments from standalone literals.
func TestResolve_Fragments(t *testing.T) {
	for _, c := range []struct {
		scripts []string
		want    []string
	}{
		{[]string{`a.js: const b="/rest/user";fetch(b+"/data-export");fetch(b+"/erasure")`, `b.js: fetch("/erasure")`}, []string{"/data-export", "/rest/user"}},
		{[]string{`a.js: const b="/rest/user";fetch(b+"/data-export")`, `b.js: fetch("/rest/user")`}, []string{"/data-export"}},
		{[]string{"a.js: const h=axios.create({baseURL:\"/api/v3\"});h.get(`/users/${id}`)"}, []string{"/api/v3", "/users/{x}"}},
		{[]string{`a.js: const b="/api/v3";const h=axios.create({baseURL:b});h.get("/users/list")`}, []string{"/api/v3", "/users/list"}},
		{[]string{`a.js: export const B="/api";`, `b.js: import{B}from"./a.js";fetch(B+"/users/list")`}, []string{"/api", "/users/list"}},
		{[]string{`a.js: const h=axios.create({baseURL:"/api/v3"});h.interceptors.use(f)`}, nil},
		{[]string{"a.js: const c=`.${p}-tooltip`;el.className=c+\" x\""}, nil},
		{[]string{"a.js: const B=\"/api/v2\";const h=axios.create({baseURL:B});const d=id=>h.delete(`/users/${id}`);d(7)"}, []string{"/api/v2", "/users/{x}"}},
		// a path whose items a route addresses - /books of /books/{x} - is a
		// collection an API serves too, not a fragment; a base is
		{[]string{"a.js: const L=\"/api/v1/books\",F=\"/api/v1/fonts\";fetch(`${L}/${id}`);fetch(`${L}/${id}/file`);fetch(`${F}/families`)"}, []string{"/api/v1/fonts", "{x}/families", "{x}/{x}", "{x}/{x}/file"}},
		{[]string{"a.js: const B=\"/api/v1\";const req=(p,o)=>fetch(`${B}/${p}`,o);req(x);req(y,{method:\"POST\"});fetch(B+\"/\"+a+\"/\"+b)"}, []string{"/", "/api/v1", "{x}/{x}"}},
		// the pieces of an argument that filled a function's routes, and of
		// a value sent with unknown parts, are no routes of their own
		{[]string{"a.js: const w=(u,p)=>{p=p||{};return fetch(u,p)};const h=e=>{w('/comments/'+e.id+'/delete',{method:'post'})};document.addEventListener('click',h);w('/comments/'+c+'/reply')"}, []string{"/comments/", "/delete", "/reply"}},
		{[]string{"a.js: fetch('/comments/'+id+'?show_tree_lines=true')"}, []string{"/comments/", "?show_tree_lines=true"}},
		{[]string{"a.js: w('/stories/preview',{method:'post'});function w(u,p){return fetch(u,p)}"}, nil},
		// an argument the function does not send keeps its literals
		{[]string{`a.js: function track(name,url){return fetch("/analytics/event",{method:"POST",body:name})}track("click","/products/"+pid+"/reviews")`}, nil},
		{[]string{`a.js: function send(u,next){show(next);return fetch(u)}send("/orders/"+id+"/items","/checkout/"+oid+"/done")`}, []string{"/items", "/orders/"}},
	} {
		if _, res := run(t, c.scripts...); !slices.Equal(res.Fragments, c.want) {
			t.Errorf("%q: fragments %q, want %q", c.scripts, res.Fragments, c.want)
		}
	}
}

// TestResolve_HostileScripts ends quickly and within bounds on any input.
func TestResolve_HostileScripts(t *testing.T) {
	deep := strings.Repeat("`${", 1500000) + strings.Repeat("}`", 1500000)
	brackets := strings.Repeat("(", 300000) + strings.Repeat(")", 300000)
	names := strings.Builder{}
	for i := range 20000 {
		names.WriteString("var a")
		names.WriteString(itoa(i))
		names.WriteString("=a")
		names.WriteString(itoa(i + 1))
		names.WriteString("+\"/x\";")
	}
	long := "const b=\"/api\";fetch(b" + strings.Repeat("+\"/s\"", 10000) + ")"
	many := strings.Builder{}
	many.WriteString(`const b="/api";`)
	for i := range 5000 {
		many.WriteString(`fetch(b+"/r`)
		many.WriteString(itoa(i))
		many.WriteString(`");`)
	}
	for _, src := range []string{deep, brackets, names.String(), long, many.String(), "`", "'", "/*", "/", "${", "\x00\xff\xfe"} {
		start := time.Now()
		got, _ := run(t, "a.js: "+src)
		if time.Since(start) > 5*time.Second {
			t.Errorf("%.20q... took %v", src, time.Since(start))
		}
		if len(got) > MaxRoutes {
			t.Errorf("%d routes", len(got))
		}
	}
}

// TestResolve_StopsWithItsContext returns what it has when ctx ends.
func TestResolve_StopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res := Resolve(ctx, []Script{{URL: site + "a.js", Source: `const b="/api";fetch(b+"/x/y")`}}, join)
	if len(res.Routes) != 0 {
		t.Errorf("routes %v after the context ended", res.Routes)
	}
}

// FuzzResolve checks that no input panics or yields a malformed route.
func FuzzResolve(f *testing.F) {
	for _, s := range []string{
		`const b="/api";fetch(b+"/x")`, "class S{b=`/a`;g(i){return this.h.get(`${this.b}/${i}`)}}",
		`import{a as b}from"./x.js";export{c as d}`, `x({1:(e,t,n)=>{n.d(t,{A:()=>r});var r="/q"}})`,
		`function lf(a,b){return a+b}function lh(e){return e.k?lf(lh(e.o),lh(e.i)):e}fetch("/api/x"+lh(q))`,
		// functions that hand themselves, or each other, on with a client
		`class S{constructor(h){this.h=h}l(){return this.h.get("/a/b")}}function A(p){reg(B,p);return new S(p)}function B(q){reg(A,q);return new S(q)}`,
		`class S{constructor(h){this.h=h}l(){return this.h.get("/a/b")}}function poll(h){new S(h).l();setTimeout(poll,5,h)}`,
		`class S{constructor(h){this.h=h}l(){return this.h.get("/a/b")}}const p={install(a,h){a.use(p,h);a.s=new S(h)}}`,
		`class S{constructor(h){this.h=h}l(){return this.h.get("/a/b")}}function F0(p){app.$s=new S(p)}function F1(q){reg(F0,q);reg(F0,q)}function F2(q){reg(F1,q);reg(F1,q)}reg(F2,1)`,
		// bases read at run time
		`const a=axios.create({baseURL:window.X});a.get("/t/"+id);fetch(window.B+"api/x/"+y,{method:"PUT"})`,
		"fetch(`${cfg.u}/m/${n}?q=1`);const b=document.baseURI;fetch(b+\"/x\"+b+\"/y\")",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		res := Resolve(ctx, []Script{{URL: site + "a.js", Source: src}, {URL: site + "x.js", Source: src}}, join)
		for _, r := range res.Routes {
			if r.Path == "" || strings.Contains(r.Path, unknown) || strings.Contains(r.Path, runtimeBase) || slices.Contains(strings.Split(r.Path, "/"), "..") || len(res.Routes) > MaxRoutes {
				t.Fatalf("route %q", r.Path)
			}
		}
		for _, r := range res.Partial {
			if !strings.HasPrefix(r.Path, "/") || strings.HasPrefix(r.Path, "//") || r.Method == "" || strings.ContainsAny(r.Path, unknown+runtimeBase+pageHost) ||
				slices.Contains(strings.Split(r.Path, "/"), "..") || len(res.Partial) > MaxRoutes {
				t.Fatalf("partial route %q %q", r.Method, r.Path)
			}
		}
	})
}

// TestResolve_NilResolver resolves imports relative to the importing script.
func TestResolve_NilResolver(t *testing.T) {
	got := Resolve(t.Context(), []Script{
		{URL: "https://app.test/js/a.js", Source: `import {B} from "./b.js#x"; fetch(B+"/users")`},
		{URL: "https://app.test/js/b.js", Source: `export const B="/api"`},
	}, nil)
	if len(got.Routes) != 1 || got.Routes[0].Path != "/api/users" {
		t.Errorf("routes %+v", got.Routes)
	}
	for _, c := range [][3]string{
		{"https://app.test/js/a.js", "../b.js", "https://app.test/b.js"},
		{"a.js", "./b.js#frag", "b.js"},
		{"https://app.test/a.js", "https://cdn.test/m.js", "https://cdn.test/m.js"},
		{"src/a.js", "../lib/b.js", "lib/b.js"},
		{"src/a.js", "/abs/b.js", "/abs/b.js"},
		{"%zz", "./b.js", "b.js"},
		{"dir/a%.js", "./b.js", "dir/b.js"},
		{"dir/a.js", "b%zz.js", "dir/b%zz.js"},
		{"dir/sub/a.js", "?x", "dir/sub/a.js"},
		{"dir/a.js", "./b.js?v=2", "dir/b.js"},
		{"src/a.js", "https://cdn.test/m.js#x", "https://cdn.test/m.js"},
	} {
		if r := Relative(c[0], c[1]); r != c[2] {
			t.Errorf("Relative(%q, %q) = %q, want %q", c[0], c[1], r, c[2])
		}
	}
}

// TestResolve_Deterministic returns the same routes in the same order.
func TestResolve_Deterministic(t *testing.T) {
	var b strings.Builder
	b.WriteString(`a.js: `)
	for _, n := range []string{"users", "orders", "items", "carts", "teams", "notes", "files", "tags"} {
		b.WriteString(`function get_` + n + `(id){return fetch("/api/` + n + `/"+id)}`)
	}
	src := b.String()
	first, _ := run(t, src)
	unsorted := func() []string {
		res := Resolve(t.Context(), []Script{{URL: site + "a.js", Source: src[len("a.js: "):]}}, nil)
		var out []string
		for _, r := range res.Routes {
			out = append(out, r.Path)
		}
		return out
	}
	want := unsorted()
	if len(want) != len(first) || len(want) != 8 {
		t.Fatalf("routes %q", want)
	}
	for range 20 {
		if got := unsorted(); !slices.Equal(got, want) {
			t.Fatalf("order changed: %q, then %q", want, got)
		}
	}
}
