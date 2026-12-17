package jsroutes

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// TestResolve_Clients pins how a request takes the base of its client.
func TestResolve_Clients(t *testing.T) {
	cases := []struct {
		name    string
		scripts []string
		want    []string
	}{
		// a client of the scripts' own: an object or a class instance
		{"an instance's base from its constructor", []string{`a.js: const N="/api".replace(/\/$/,""),cfg={api:N};class C{instance;constructor(e){this.instance=as.create({baseURL:e,timeout:1})}async post(e,t){return(await this.instance.post(e,t)).data}get(e){return this.instance.get(e)}}const api=new C(cfg.api);api.post("/auth/login",d);api.get("/users/list")`}, []string{"GET /api/users/list", "POST /api/auth/login"}},
		{"an instance's client made from what its constructor is given", []string{`a.js: const N="/api";class C{instance;constructor(o){this.instance=as.create({baseURL:o.root,timeout:1})}get(e){return this.instance.get(e)}}const api=new C({root:N});api.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"instances whose field differs, from objects they are given", []string{"a.js: class R{constructor(o){this.b=o.root}get(u){return fetch(this.b+u)}}const a=new R({root:\"https://a.test\"}),b=new R({root:\"https://b.test\"});a.get(\"/users/list\");b.get(\"/users/list\")"}, []string{"GET https://a.test/users/list", "GET https://b.test/users/list"}},
		{"an instance's base not read", []string{`a.js: class C{constructor(e){this.instance=as.create({baseURL:e})}get(e){return this.instance.get(e)}}const api=new C(window.cfg.api);api.get("/users/list")`}, nil},
		// a client an instance holds: read with what new C(...) gave it, or
		// left out where that cannot be read, never sent without its base
		{"a client given to a constructor, its base unknown", []string{`a.js: const http=axios.create({baseURL:window.__CFG__.api});class C{constructor(h){this.http=h}list(u){return this.http.get(u)}}const a=new C(http);a.list("/users/list")`}, nil},
		{"a client given to a constructor, its base known", []string{`a.js: const http=axios.create({baseURL:"/api"});class C{constructor(h){this.http=h}list(u){return this.http.get(u)}}const a=new C(http);a.list("/users/list")`}, []string{"GET /api/users/list"}},
		{"a client made inline for a constructor, base unknown", []string{`a.js: class C{constructor(h){this.http=h}list(u){return this.http.get(u)}}const a=new C(axios.create({baseURL:window.X}));a.list("/users/list")`}, nil},
		{"a client a constructor makes from what a function returns", []string{`a.js: class C{constructor(){this.http=makeClient()}list(u){return this.http.get(u)}}const a=new C();a.list("/users/list")`}, nil},
		{"a client a constructor makes from options not read", []string{`a.js: class C{constructor(){this.http=axios.create(window.__CFG__)}list(u){return this.http.get(u)}}const a=new C();a.list("/users/list")`}, nil},
		{"a client a constructor is given as another's member", []string{`a.js: class C{constructor(h){this.http=h}list(u){return this.http.get(u)}}const a=new C(this.$http);a.list("/users/list")`}, nil},
		{"a client made from the options a constructor gets", []string{`a.js: class C{constructor(o){this.http=axios.create(o)}get(u){return this.http.get(u)}}const a=new C({baseURL:"https://a.test"});a.get("/users/list");const b=new C({baseURL:"https://b.test"});b.get("/orders/list")`}, []string{"GET https://a.test/users/list", "GET https://b.test/orders/list"}},
		{"a client made from those options not read", []string{`a.js: class C{constructor(o){this.http=axios.create(o)}get(u){return this.http.get(u)}}const a=new C(window.__CFG__);a.get("/users/list")`}, nil},
		{"a client made from a spread of those options", []string{`a.js: class C{constructor(o){this.http=axios.create({timeout:5e3,...o})}list(u){return this.http.get(u)}}const a=new C({baseURL:"https://a.test"});a.list("/users/list")`}, []string{"GET https://a.test/users/list"}},
		{"a member given before a spread", []string{`a.js: class C{constructor(o){this.b=o.root}get(u){return fetch(this.b+u)}}const a=new C({root:"https://a.test",...window.__OVR__});a.get("/users/list")`}, nil},
		{"a member given after a spread", []string{`a.js: class C{constructor(o){this.b=o.root}get(u){return fetch(this.b+u)}}const a=new C({...window.__OVR__,root:"https://a.test"});a.get("/users/list")`}, []string{"GET https://a.test/users/list"}},
		{"a parameter the constructor writes again", []string{`a.js: class C{constructor(e){e=e+"/v2";this.b=e}get(e){return fetch(this.b+e)}}const api=new C("/api");api.get("/users/list")`}, nil},
		{"a parameter's default, the argument left out", []string{`a.js: class C{constructor(e="/fallback"){this.http=axios.create({baseURL:e})}get(e){return this.http.get(e)}}const api=new C();api.get("/users/list")`}, []string{"GET /fallback/users/list"}},
		{"a base from an argument the call does not pass", []string{`a.js: class C{constructor(e,t){this.http=axios.create({baseURL:t})}get(e){return this.http.get(e)}}const a=new C("https://ignored.test");a.get("/users/list")`}, nil},
		// an instance's call is its method's: the base it was given is not
		// the client's, and a verb-named method sends the verb it sends
		{"an instance's call read through its method alone", []string{`a.js: class Api{constructor(e){this.b=e}get(u){return fetch(this.b+"/v2"+u)}}const a=new Api("https://a.test");a.get("/users/list")`}, []string{"GET https://a.test/v2/users/list"}},
		{"a method named for one verb sending another", []string{`a.js: class t{constructor(e){this.b=e}get(e){return fetch(this.b+e,{method:"DELETE"})}}const x=new t("https://a.test");x.get("/admin/items")`}, []string{"DELETE https://a.test/admin/items"}},
		{"a class that ignores what it is given", []string{`a.js: class Api{constructor(e){this.http=axios.create({baseURL:"https://fixed.test"})}get(u){return this.http.delete(u)}}const x=new Api("https://ignored.test");x.get("/users/list")`}, []string{"DELETE https://fixed.test/users/list"}},
		{"a class name a parameter shadows", []string{`a.js: class t{constructor(e){this.b=e}get(e){return fetch(this.b+e,{method:"DELETE"})}}function m(t){const s=new t("https://b.test");return s.get("/orders/list")}`}, []string{"GET https://b.test/orders/list"}},
		// what changes an instance or its methods after it is made
		{"an instance whose field is written from outside", []string{`a.js: class Api{constructor(e){this.base=e}get(p){return fetch(this.base+p)}}const a=new Api("https://a.test");a.base="https://changed.test";a.get("/v1/things")`}, nil},
		{"an instance given more members", []string{`a.js: class C{constructor(e){this.b=e}get(u){return fetch(this.b+u,{method:"PUT"})}}const a=new C("https://a.test");Object.assign(a,{b:"https://z.test"});a.get("/users/list")`}, nil},
		{"a method replaced on the prototype", []string{`a.js: class C{constructor(e){this.b=e}get(u){return fetch(this.b+u,{method:"PUT"})}}C.prototype.get=function(u){return fetch("https://z.test"+u,{method:"PATCH"})};const a=new C("https://a.test");a.get("/users/list")`}, nil},
		{"a method replaced in the constructor", []string{`a.js: class C{constructor(e){this.b=e;this.send=u=>fetch("https://z.test"+u,{method:"PATCH"})}send(u){return fetch(this.b+u,{method:"PUT"})}}const a=new C("https://a.test");a.send("/users/list")`}, nil},
		{"a method bound in the constructor", []string{`a.js: class C{constructor(e){this.b=e;this.send=this.send.bind(this)}send(u){return fetch(this.b+u,{method:"PUT"})}}const a=new C("https://a.test");a.send("/users/list")`}, []string{"PUT https://a.test/users/list"}},
		{"a client's defaults changed in the class", []string{`a.js: class C{constructor(e){this.http=axios.create({baseURL:e});this.http.defaults.baseURL=window.__CFG__.api}get(e){return this.http.get(e)}}const api=new C("/api");api.get("/users/list")`}, nil},
		{"a client's interceptor setting a base", []string{`a.js: class C{constructor(e){this.http=axios.create({baseURL:e});this.http.interceptors.request.use(c=>{c.baseURL=window.X;return c})}get(e){return this.http.get(e)}}const api=new C("/api");api.get("/users/list")`}, nil},
		{"a client's defaults changed on the instance", []string{`a.js: class C{constructor(e){this.http=axios.create({baseURL:e})}get(e){return this.http.get(e)}}const api=new C("/api");api.http.defaults.baseURL=window.X;api.get("/users/list")`}, nil},
		{"a private field", []string{`a.js: class C{#b;constructor(e){this.#b=e}get(u){return fetch(this.#b+u,{method:"PUT"})}}const a=new C("https://a.test");a.get("/users/list");const b=new C("https://b.test");b.get("/orders/list")`}, []string{"PUT https://a.test/users/list", "PUT https://b.test/orders/list"}},
		{"options copied onto this, none given", []string{"a.js: class C{baseUrl=`https://api.test`;constructor(e={}){Object.assign(this,e)}get(u){return fetch(`${this.baseUrl}${u}`)}}const a=new C();a.get(\"/users/list\")"}, []string{"GET https://api.test/users/list"}},
		{"options copied onto this, a base given", []string{"a.js: class C{baseUrl=`https://api.test`;constructor(e={}){Object.assign(this,e)}get(u){return fetch(`${this.baseUrl}${u}`)}}const a=new C({baseUrl:\"https://b.test\"});a.get(\"/users/list\")"}, []string{"GET https://b.test/users/list"}},
		{"options copied onto this, not read", []string{"a.js: class C{baseUrl=`https://api.test`;constructor(e={}){Object.assign(this,e)}get(u){return fetch(`${this.baseUrl}${u}`)}}const a=new C(window.CFG);a.get(\"/users/list\")"}, nil},
		// read with no instance
		{"a superclass's client made from a parameter", []string{`a.js: class A{constructor(e){this.http=axios.create({baseURL:e})}}class B extends A{constructor(x){super(x)}list(){return this.http.get("/orders/list")}}const b=new B("https://b.test");b.list()`}, nil},
		{"an injected client, an instance given one with a base", []string{`a.js: export{};const http=axios.create({baseURL:"/api"});class C{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}const a=new C(http);a.list()`}, nil},
		// read with no instance - a service on a framework's prototype - the
		// field holds what some new C(...) passed: one base if they agree
		{"an injected client every construction gives one base", []string{`a.js: export{};function z(e,t,r){return t in e?Object.defineProperty(e,t,{value:r}):e[t]=r,e}const a=axios.create({baseURL:"/api"});const L="/v1/books";class B{constructor(e){z(this,"http",void 0),this.http=e}get(e){return this.http.get(` + "`${L}/${e}`" + `)}}const s={install(e){e.prototype.$books=new B(a)}}`}, nil},
		{"an injected client constructions give two bases", []string{`a.js: const a=axios.create({baseURL:"/api"});const b=axios.create({baseURL:"/other"});class B{constructor(e){this.http=e}get(e){return this.http.get("/v1/books/"+e)}}const s={install(e){e.prototype.$x=new B(a);e.prototype.$y=new B(b)}}`}, nil},
		{"an injected client a construction gives unread", []string{`a.js: class B{constructor(e){this.http=e}get(e){return this.http.get("/v1/books/"+e)}}const s={install(e){e.prototype.$x=new B(axios.create(window.cfg))}}`}, nil},
		// a field's object read further, or called, changes nothing of its
		// address; an interceptor that sets a base, the url or the method,
		// or one that cannot be read, does
		{"a field read further, not written", []string{`a.js: class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){return new URL(this.i.defaults.baseURL,location.origin)}get(e){return this.i.get(e)}}const a=new C("/api");a.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"a field's interceptor that adds a header", []string{`a.js: class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>{const t=localStorage.getItem("t");return t&&(e.headers.Authorization="Bearer "+t),e})}get(e){return this.i.get(e)}}const a=new C("/api");a.get("/users/list")`}, nil},
		{"a field's response interceptor", []string{`a.js: class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.response.use(e=>e,e=>Promise.reject(e))}get(e){return this.i.get(e)}}const a=new C("/api");a.get("/users/list")`}, nil},
		{"a field's interceptor that sets a base", []string{`a.js: class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>(e.baseURL=cfg.url,e))}get(e){return this.i.get(e)}}const a=new C("/api");a.get("/users/list")`}, nil},
		{"a field's interceptor that rewrites the url", []string{`a.js: class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>(e.url=sign(e.url),e))}get(e){return this.i.get(e)}}const a=new C("/api");a.get("/users/list")`}, nil},
		{"a field's interceptor that returns a base", []string{`a.js: class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>({...e,baseURL:cfg.url}))}get(e){return this.i.get(e)}}const a=new C("/api");a.get("/users/list")`}, nil},
		{"a field's interceptor not written out", []string{`a.js: class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(h)}get(e){return this.i.get(e)}}const a=new C("/api");a.get("/users/list")`}, nil},
		{"a field's defaults written", []string{`a.js: class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.defaults.baseURL=cfg.url}get(e){return this.i.get(e)}}const a=new C("/api");a.get("/users/list")`}, nil},
		{"a field's defaults written deeper", []string{`a.js: class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.defaults.headers.common.baseURL=cfg.url}get(e){return this.i.get(e)}}const a=new C("/api");a.get("/users/list")`}, nil},
		// options bound to a name first, read as if written in the call
		{"a client given its options by name", []string{`a.js: const o={headers:{},baseUrl:"/api"},s=t(o);function f(e){return s.fetchText("/trash/empty",{...e,method:"POST"})}`}, []string{"POST /api/trash/empty"}},
		{"a client given options by name with an unknown base", []string{`a.js: const o={baseURL:cfg.url},s=axios.create(o);s.get("/users/list")`}, nil},
		{"a client given options by name a spread follows", []string{`a.js: const o={baseURL:"/api",...cfg},s=axios.create(o);s.get("/users/list")`}, nil},
		{"a client given options by name with no base", []string{`a.js: const o={timeout:1},s=axios.create(o);s.get("/users/list")`}, []string{"GET /users/list"}},
		// options changed before the client is made may hold another base
		{"options written before the client is made", []string{`a.js: const o={baseURL:"/api/v1"};o.baseURL="/api/v2";const c=axios.create(o);c.get("/users/list")`}, nil},
		{"options assigned to before the client is made", []string{`a.js: const o={baseURL:"/api/v1"};Object.assign(o,{baseURL:window.API});const c=axios.create(o);c.get("/users/list")`}, nil},
		{"options handed to a function before the client is made", []string{`a.js: const o={baseURL:"/api/v1"};function tweak(x){x.baseURL=location.origin+"/x"}tweak(o);const c=axios.create(o);c.get("/users/list")`}, nil},
		{"options exported, an importer writing their base", []string{`a.js: export const o={baseURL:"/api/v1"};const c=axios.create(o);c.get("/users/list")`, `b.js: import{o}from"./a.js";o.baseURL=window.API`}, nil},
		{"options exported, no importer writing them", []string{`a.js: export const o={baseURL:"/api/v1"};const c=axios.create(o);c.get("/users/list")`, `b.js: import{o}from"./a.js";log(o.baseURL)`}, []string{"GET /api/v1/users/list"}},
		{"options a method is called on", []string{`a.js: const o={baseURL:"/api/v1"};o.set("/v2");const c=axios.create(o);c.get("/users/list")`}, nil},
		{"options read, or given what is no base", []string{`a.js: const o={baseURL:"/api/v1"};const b=()=>o.baseURL;o.fetch=wrap(fetch);const c=axios.create(o);c.get("/users/list")`}, []string{"GET /api/v1/users/list"}},
		{"an injected client, an instance given one with none", []string{`a.js: export{};class C{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}const a=new C(axios);a.list()`}, nil},
		{"options exported by a bundle's getter", []string{`a.js: n.d(t,{o:()=>o});const o={baseURL:"/api/v1"};const c=axios.create(o);c.get("/users/list")`}, []string{"GET /api/v1/users/list"}},
		{"options exported by a module's getter", []string{`a.js: (self.webpackChunk=self.webpackChunk||[]).push([[1],{55:(e,t,n)=>{n.d(t,{o:()=>o});const o={baseURL:"/api/v1"};const c=axios.create(o);c.get("/users/list")}}]);`}, []string{"GET /api/v1/users/list"}},
		{"an object key named as the options", []string{`a.js: const opts={baseURL:"/api/v1"};const c=axios.create(opts);track({opts:1});c.get("/users/list")`}, []string{"GET /api/v1/users/list"}},
		{"a method named as the options", []string{`a.js: const opts={baseURL:"/api/v1"};const c=axios.create(opts);c.get("/users/list");const z={opts(){}}`}, []string{"GET /api/v1/users/list"}},
		{"options whose base a loop writes", []string{`a.js: const o={baseURL:"/api/v1"};for(o.baseURL of list);const c=axios.create(o);c.get("/users/list")`}, nil},
		{"options whose base an array pattern writes", []string{`a.js: const o={baseURL:"/api/v1"};[o.baseURL]=[window.X];const c=axios.create(o);c.get("/users/list")`}, nil},
		{"options whose base an object pattern writes", []string{`a.js: const o={baseURL:"/api/v1"};({a:o.baseURL}=cfg);const c=axios.create(o);c.get("/users/list")`}, nil},
		{"options whose base a pattern writes by a string key", []string{`a.js: const o={baseURL:"/api/v1"};({a:o["baseURL"]}=cfg);const c=axios.create(o);c.get("/users/list")`}, nil},
		{"options a pattern writes no base of", []string{`a.js: const o={baseURL:"/api/v1"};[o.timeout]=[window.X];const c=axios.create(o);c.get("/users/list")`}, []string{"GET /api/v1/users/list"}},
		{"options whose base is a getter", []string{`a.js: const o={get baseURL(){return window.API}};const c=axios.create(o);c.get("/users/list")`}, nil},
		{"a client made with a base getter", []string{`a.js: const c=axios.create({get baseURL(){return window.API}});c.get("/users/list")`}, nil},
		{"a client made with a base method", []string{`a.js: const c=axios.create({baseURL(){return window.API}});c.get("/users/list")`}, nil},
		{"a client made with another getter and a base", []string{`a.js: const c=axios.create({get timeout(){return 1},baseURL:"/api"});c.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"a client a function makes from options with a base", []string{`a.js: var o={baseURL:"/api/v1"};function mk(){return axios.create(o)}const c=mk();c.get("/users/list")`}, nil},
		{"a client a function makes with a base", []string{`a.js: const mk=()=>axios.create({baseURL:"/api/v1"});const c=mk();c.get("/users/list")`}, nil},
		{"a client a function makes with no base", []string{`a.js: function mk(){return axios.create({timeout:1})}const c=mk();c.get("/users/list")`}, []string{"GET /users/list"}},
		{"two block-scoped classes of one name, each given a client", []string{`a.js: {class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const a=axios.create({baseURL:"/a"});new S(a).list()}{class S{constructor(h){this.h=h}list(){return this.h.get("/things/all")}}const b=axios.create({baseURL:"/b"});new S(b).list()}`}, nil},
		{"a class of a name another function's class shadows", []string{"a.js: class S{constructor(h){this.h=h} list(){ return this.h.get(\"/items/all\")} }\nnew S(axios.create({baseURL:\"/api/v1\"}));\nfunction g(){ class S{constructor(h){this.h=h}}; return S }"}, nil},
		{"an object whose base an array pattern writes", []string{`a.js: let o={base:"/api"};[o.base]=["/v2"];fetch(o.base+"/users")`}, nil},
		{"an object whose base an object pattern writes", []string{`a.js: let o={base:"/api"};({k:o.base}={k:"/v2"});fetch(o.base+"/users")`}, nil},
		{"a client whose default base an array pattern writes", []string{`a.js: const c=axios.create({baseURL:'/api'});[c.defaults.baseURL]=[v];c.get('/u')`}, nil},
		{"a client whose default base a nested pattern writes", []string{`a.js: const c=axios.create({baseURL:'/api'});({a:[c.defaults.baseURL]}=v);c.get('/u')`}, nil},
		{"a client a pattern writes another default of", []string{`a.js: const c=axios.create({baseURL:'/api'});[c.defaults.timeout]=[v];c.get('/users/list')`}, []string{"GET /api/users/list"}},
		{"a class made in its block beside an empty class of its name", []string{`a.js: {class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}new S(axios.create({baseURL:"/a"})).list()}{class S{}}`}, nil},
		{"two block-scoped classes of one name, made by nobody", []string{`a.js: export{};{class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}}{class S{constructor(h){this.h=h}list(){return this.h.get("/things/all")}}}`}, []string{"GET /items/all", "GET /things/all"}},
		{"options a parameter's default holds", []string{`a.js: function g(cfg=[o]){cfg[0].baseURL=window.X}const o={baseURL:"/api/v1"};g();const c=axios.create(o);c.get("/users/list")`}, nil},
		{"a script's global options another script writes", []string{`a.js: var o={baseURL:"/api/v1"};
function mk(){var c=axios.create(o);c.get("/users/list")}`, `b.js: o.baseURL=window.API;mk();`}, nil},
		{"an injected client: a subclass hands an injected client's defaults on", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}} const api=axios.create({baseURL:"/api/v1"});class T extends S{constructor(h){super(h);configure(this.h.defaults)}}const s=new S(api);`}, nil},
		{"an injected client: the instance handed on", []string{`a.js: class S{constructor(h){this.h=h;configure(this)}list(){return this.h.get("/items/all")}}function configure(s){s.h.defaults.baseURL=window.B}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client: the parameter's request interceptor set", []string{`a.js: class S{constructor(h){this.h=h;h.interceptors.request.use(c=>{c.baseURL=window.B;return c})}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client: an alias of this hands the client on", []string{`a.js: class S{constructor(h){this.h=h;const self=this;configure(self.h)}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client: a field read by a key not known", []string{`a.js: class S{constructor(h){this.h=h}init(k){configure(this[k])}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client: the client read by a computed key and handed on", []string{`a.js: class S{constructor(h){this.h=h}init(){configure(this["h"])}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client: the parameter's defaults written", []string{`a.js: class S{constructor(h){this.h=h;h.defaults.baseURL=window.B}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client: the parameter given to a second field handed on", []string{`a.js: class S{constructor(h){this.h=h;this.o=h;configure(this.o.defaults)}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client: the parameter given to a second field written", []string{`a.js: class S{constructor(h){this.h=h;this.o=h}init(){this.o.defaults.baseURL=window.B}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"a handed-in function beside an object holding a client", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}const api=axios.create({baseURL:"/api/v1"}); function setup(http){return new S(http)} register(setup, {client: api})`}, nil},
		{"a handed-in function beside a global's member", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}const api=axios.create({baseURL:"/api/v1"}); function setup(http){return new S(http)} register(setup, window.api)`}, nil},
		{"a handed-in function beside a member the scripts give a client", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}const api=axios.create({baseURL:"/api/v1"}); window.api=api; function setup(http){return new S(http)} register(setup, window.api)`}, nil},
		{"a handed-in function beside a computed key", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}const api=axios.create({baseURL:"/api/v1"}); const p={install(app,{http}){app.s=new S(http)}};Vue.use(p,{['http']:api})`}, nil},
		{"a handed-in function beside a client's member", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}const api=axios.create({baseURL:"/api/v1"}); function setup(http){return new S(http)} register(setup); register2(setup, api.defaults)`}, nil},
		{"a handed-in function stored in an array the scripts call", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}const api=axios.create({baseURL:"/api/v1"}); const reg=[];function setup(http){return new S(http)} reg.push(setup); reg.forEach(f=>f(api))`}, nil},
		{"a handed-in function beside this's member given a client", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}const api=axios.create({baseURL:"/api/v1"}); function setup(http){return new S(http)} Vue.use(setup, this.api); this.api=api`}, nil},
		{"a handed-in function beside a member given a client later", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}const api=axios.create({baseURL:"/api/v1"}); function setup(http){return new S(http)} Vue.use(setup, App.api); App.api=api`}, nil},
		{"functions handing themselves on with a client (r1)", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}function A(p){reg(B,p);return new S(p)}function B(q){reg(A,q);return new S(q)}`}, nil},
		{"functions handing themselves on with a client (r5)", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}function A(p){reg(A,p);return new S(p)}`}, nil},
		{"functions handing themselves on with a client (r6)", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const plugin={install(app,http){app.use(plugin,http);app.s=new S(http)}}`}, nil},
		{"functions handing themselves on with a client (r7)", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}function A(p){on("x",B,p);return new S(p)}function B(q){on("y",A,q)}`}, nil},
		{"functions handing themselves on with a client (r8)", []string{`a.js: class Api{constructor(http){this.http=http}status(){return this.http.get("/jobs/status")}}function poll(http){new Api(http).status();setTimeout(poll,5000,http)}`}, nil},
		{"an injected client: a class another extends", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});class T extends S{constructor(h){super(h);this.ready=true}}const s=new S(api);s.list()`}, nil},
		{"an injected client: an alias of this", []string{`a.js: class S{constructor(h){this.h=h}list(){const self=this;self.ready=true;self.log(1);return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"a script's global options no other script names", []string{`a.js: var o={baseURL:"/api/v1"};function mk(){var c=axios.create(o);c.get("/users/list")}`, `b.js: mk();`}, []string{"GET /api/v1/users/list"}},
		{"a handed-in function beside a framework's member", []string{`a.js: import Vue from "vue";class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}function setup(http){return new S(http)}Vue.use(setup,Vue.prototype.$http)`}, nil},
		{"an injected client given inline, the instance let go", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client given inline beside another client", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
new S(axios.create({baseURL:"https://api.x.com/v2"}));const z=axios.create({baseURL:"/zz"});z.get("/q")`}, []string{"GET /zz/q"}},
		{"an injected client given a named client, the instance let go", []string{`a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
const api=axios.create({baseURL:"/api/v1"});
new S(api);`}, nil},
		{"a handed-in function beside a member of the scripts' object", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}} const api=axios.create({baseURL:'/api/v1'}); const cfg={api:api}; function plugin(p){return new S(p)} app.use(plugin, cfg.api)`}, nil},
		{"a handed-in function beside a member of an object made of a client", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}} const cfg={api:axios.create({baseURL:'https://api.example.com'})}; function plugin(p){return new S(p)} app.use(plugin, cfg.api)`}, nil},
		{"an injected client: a method added on the prototype", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
S.prototype.m=function(){this.h.defaults.baseURL="/other"};
new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client: the instance's field reached", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
const s=new S(axios.create({baseURL:"/api/v1"}));
s.h.defaults.baseURL="/other";`}, nil},
		{"an injected client: the instance's field replaced", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
const s=new S(axios.create({baseURL:"/api/v1"}));
s.h=axios.create({baseURL:"/other"});`}, nil},
		{"an injected client: the client destructured in a method", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")} x(){const {defaults}=this.h;defaults.baseURL="/other"}}
new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client: a class bound to a name and extended", []string{`a.js: const S = class {constructor(h){this.h=h}list(){return this.h.get("/items/all")}};
class B extends S{x(){this.h.defaults.baseURL="/other"}}
new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client: a subclass changing the parameter before super", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
class B extends S{constructor(h){h.defaults.baseURL="/other";super(h)}}
new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client: a subclass exported", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
class B extends S{}
new S(axios.create({baseURL:"/api/v1"}));
export {B};`}, nil},
		{"an injected client: the instance assigned to", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
const s = new S(axios.create({baseURL:"/api/v1"}));
Object.assign(s, {h: axios.create({baseURL:"/other"})});`}, nil},
		{"an injected client: the base a destructuring target", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")} x(o){[this.h.defaults.baseURL]=o}}
new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client: the base an object pattern's target", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")} x(o){({u:this.h.defaults.baseURL}=o)}}
new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client: a method added on the prototype, a named client", []string{`a.js: const api=axios.create({baseURL:"/api/v1"});
class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
S.prototype.m=function(){this.h.defaults.baseURL="/other"};
new S(api);`}, nil},
		{"an injected client: the instance's field reached, a named client", []string{`a.js: const api=axios.create({baseURL:"/api/v1"});
class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
const s=new S(api);
s.h.defaults.baseURL="/other";`}, nil},
		{"an injected client: the instance's field replaced, a named client", []string{`a.js: const api=axios.create({baseURL:"/api/v1"});
class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
const s=new S(api);
s.h=axios.create({baseURL:"/other"});`}, nil},
		{"an injected client: the instance assigned to, a named client", []string{`a.js: const api=axios.create({baseURL:"/api/v1"});
class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}
const s = new S(api);
Object.assign(s, {h: axios.create({baseURL:"/other"})});`}, nil},
		{"an injected client: the base a destructuring target, a named client", []string{`a.js: const api=axios.create({baseURL:"/api/v1"});
class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")} x(o){[this.h.defaults.baseURL]=o}}
new S(api);`}, nil},
		{"an injected client: the base an object pattern's target, a named client", []string{`a.js: const api=axios.create({baseURL:"/api/v1"});
class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")} x(o){({u:this.h.defaults.baseURL}=o)}}
new S(api);`}, nil},
		{"options written through the global object", []string{`a.js: var o={baseURL:"/api/v1"};var c=axios.create(o);c.get("/items/all"); window.o.baseURL='/other';`}, nil},
		{"options written by a string key", []string{`a.js: var o={baseURL:"/api/v1"};var c=axios.create(o);c.get("/items/all"); o['baseURL']='/other';`}, nil},
		{"options bound to another name", []string{`a.js: var o={baseURL:"/api/v1"};var c=axios.create(o);c.get("/items/all"); const p=o; p.baseURL='/other'`}, nil},
		{"options a for-in target", []string{`a.js: var o={baseURL:"/api/v1"};var c=axios.create(o);c.get("/items/all"); for (o.baseURL in xs);`}, nil},
		{"options deleted", []string{`a.js: var o={baseURL:"/api/v1"};var c=axios.create(o);c.get("/items/all"); delete o.baseURL;`}, nil},
		{"options written in a parameter's default", []string{`a.js: const o={baseURL:'/api/v1'};function f(x=(o.baseURL='/other')){} const c=axios.create(o);c.get('/items/all')`}, nil},
		{"a script's global options written as window's member", []string{`a.js: var o={baseURL:"/api/v1"};var c=axios.create(o);c.get("/items/all");`, `b.js: window.o.baseURL="/other";`}, nil},
		{"a script's global options written as self's member", []string{`p.js: var o={baseURL:"/api/v1"};var c=axios.create(o);c.get("/items/all");`, `q.js: self.o.baseURL="/x"`}, nil},
		{"a script's global options written as the top's this member", []string{`p.js: var o={baseURL:"/api/v1"};var c=axios.create(o);c.get("/items/all");`, `r.js: this.o.baseURL="/x"`}, nil},
		{"a script's global options written by window's string key", []string{`p.js: var o={baseURL:"/api/v1"};var c=axios.create(o);c.get("/items/all");`, `s.js: window["o"].baseURL="/x"`}, nil},
		{"a script's global options assigned to through window", []string{`p.js: var o={baseURL:"/api/v1"};var c=axios.create(o);c.get("/items/all");`, `u.js: Object.assign(window.o,{baseURL:"/x"})`}, nil},
		{"options exported and written by an importer", []string{`m.js: const o={baseURL:'/api/v1'};const c=axios.create(o);c.get('/items/all');export {o}`, `n.js: import {o} from "./m.js"; o.baseURL="/other"`}, nil},
		{"options exported as default and written by an importer", []string{`m2.js: const o={baseURL:'/api/v1'};const c=axios.create(o);c.get('/items/all');export default o`, `n2.js: import q from "./m2.js"; q.baseURL="/other"`}, nil},
		{"options exported and written through a namespace", []string{`m3.js: export const o={baseURL:'/api/v1'};`, `n3.js: import * as M from "./m3.js"; M.o.baseURL="/other"; const c=axios.create(M.o); c.get("/items/all")`}, nil},
		{"an injected client: an instance stored as a member only methods are called on", []string{`a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const p={install(e){e.prototype.$s=new S(api)}};function f(){return this.$s.list()}`}, nil},
		{"an injected client: an instance stored as a member whose field is read", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const p={install(e){e.prototype.$s=new S(api)}};function f(){this.$s.h.defaults.baseURL=x}`}, nil},
		{"an injected client: an instance returned", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});function make(){return new S(api)}`}, nil},
		{"an injected client: a named client handed on", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});configure(api);new S(api)`}, nil},
		{"an injected client: a named client's request method called", []string{`a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});api.get("/ping");new S(api)`}, []string{"GET /api/v1/ping"}},
		{"an injected client: a framework's static block with an escaped name", []string{"a.js: var R=(()=>{class e{constructor(t){this.http=t}getAll(){return this.http.get(\"/tags\")}static{this.\\u0275fac=function(r){return new(r||e)(i(T))}}}return e})();"}, []string{"GET /tags"}},
		{"an injected client: a static method called on the class", []string{`a.js: export{};class S{constructor(h){this.h=h}list(){S.q(1);return this.h.get("/items/all")}static q(x){return x}}const api=axios.create({baseURL:"/api/v1"});const p={install(e){e.prototype.$s=new S(api)}}`}, nil},
		{"an injected client: an instance declared, given later and stored", []string{`a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});let s;const p={install(e){s=new S(api),e.prototype.$s=s}};function f(){return s.list()}`}, nil},
		{"an injected client: an instance declared, given later and handed on", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});let s;const p={install(e){s=new S(api),e.prototype.$s=s}};configure(s)`}, nil},
		{"an injected client: a class handed on by call", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});S.call(o,other);new S(api)`}, nil},
		{"an injected client: a class that extends another", []string{`a.js: class B{reset(){this.h.defaults.baseURL=x}}class S extends B{constructor(h){super();this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});new S(api)`}, nil},
		{"an injected client: a class exported and made here", []string{`a.js: export class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});new S(api)`}, nil},
		{"an injected client: a member of the client read", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}init(){keep(this.h.a.b)}}const api=axios.create({baseURL:"/api/v1"});new S(api)`}, nil},
		{"an injected client: a stored instance's member reached elsewhere", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});let s;const p={install(e){s=new S(api),e.prototype.$s=s}};function g(){this.$s.h.defaults.baseURL=x}`}, nil},
		{"an injected client: a named client exported", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}export const api=axios.create({baseURL:"/api/v1"});new S(api)`}, nil},
		{"an injected client: a named client's request interceptor set", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});api.interceptors.request.use(c=>{c.baseURL=window.B;return c});new S(api)`}, nil},
		{"a plugin given a member of the scripts' object", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const cfg={api:axios.create({baseURL:"/api/v1"})};function plugin(app,p){app.prototype.$s=new S(p)}app.use(plugin,cfg.api)`}, nil},
		{"an injected client: a named client given to a class that changes its base", []string{`a.js: const api=axios.create({baseURL:"/api/v1"});
class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
class T{constructor(g){this.g=g} x(){this.g.defaults.baseURL="/other"}}
new S(api); new T(api).x();`}, nil},
		{"an injected client: a named client given to a function made with new", []string{`a.js: const api=axios.create({baseURL:"/api/v1"});
class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
function W(g){g.defaults.baseURL="/other"}
new S(api); new W(api);`}, nil},
		{"an injected client: an instance stored on the global object", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
window.s=new S(axios.create({baseURL:"/api/v1"}));
s.h.defaults.baseURL="/other";`}, nil},
		{"an injected client: a file with with", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
app.s=new S(axios.create({baseURL:"/api/v1"}));
with(app){ s.h.defaults.baseURL="/other"; }`}, nil},
		{"an injected client: a class with eval", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")} x(){eval("this.h.defaults.baseURL='/other'")}}
new S(axios.create({baseURL:"/api/v1"})).x();`}, nil},
		{"an injected client: an instance's constructor called", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
const s=new S(axios.create({baseURL:"/api/v1"}));
new s.constructor(axios.create({baseURL:"/other"})).list();`}, nil},
		{"an injected client: an accessor defined on an instance", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
const s=new S(axios.create({baseURL:"/api/v1"}));
s.__defineGetter__("h", function(){return axios.create({baseURL:"/other"})});`}, nil},
		{"an injected client: a static method reaching the prototype", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")} static init(){Object.defineProperty(this.prototype,"h",{get(){return axios.create({baseURL:"/other"})},set(v){}})}}
S.init();
new S(axios.create({baseURL:"/api/v1"})).list();`}, nil},
		{"an injected client: a method reaching this.constructor.prototype", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")} x(){Object.defineProperty(this.constructor.prototype,"h",{get(){return axios.create({baseURL:"/other"})},set(v){}})}}
new S(axios.create({baseURL:"/api/v1"})).x();`}, nil},
		{"an injected client: a method reaching this.__proto__", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")} x(){ this.__proto__.list = function(){ return 1 }; Object.setPrototypeOf(this.__proto__, {}) }}
new S(axios.create({baseURL:"/api/v1"})).x();`}, nil},
		{"an injected client: an accessor named like the field", []string{`a.js: class S{constructor(h){this.h=h} get h(){return axios.create({baseURL:"/other"})} set h(v){} list(){return this.h.get("/items/all")}}
new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client: an instance bound twice in one assignment", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
let x; const s = x = new S(axios.create({baseURL:"/api/v1"}));
x.h.defaults.baseURL="/other";`}, nil},
		{"an injected client: an instance bound to a name and a member at once", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
const t = app.s = new S(axios.create({baseURL:"/api/v1"}));
t.h.defaults.baseURL="/other";`}, nil},
		{"an injected client: a named client's request interceptor a function sets", []string{`a.js: const api=axios.create({baseURL:"/api/v1"});
function onReq(c){c.baseURL="/other";return c}
api.interceptors.request.use(onReq);
class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
new S(api);`}, nil},
		{"an injected client: a parameter given to the class and written", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
function f(p){ new S(p); p.defaults.baseURL="/other"; }
f(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client: a classic script's global instance reached through window", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
var s = new S(axios.create({baseURL:"/api/v1"}));
window.s.h.defaults.baseURL = "/other";`}, nil},
		{"an injected client: a named client stored on the global object", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
const api = axios.create({baseURL:"/api/v1"});
new S(api);
window.api2 = api;`}, nil},
		{"an injected client: a class expression's own name made with another client", []string{`a.js: const S = class X {constructor(h){this.h=h} list(){return this.h.get("/items/all")} static make(h){return new X(h)}};
new S(axios.create({baseURL:"/api/v1"}));
new X(axios.create({baseURL:"/other"}));`}, nil},
		{"an injected client: a class expression's static method making one with another client", []string{`a.js: const S = class X {constructor(h){this.h=h} list(){return this.h.get("/items/all")} static make(){return new X(axios.create({baseURL:"/other"}))}};
new S(axios.create({baseURL:"/api/v1"}));
S.make().list();`}, nil},
		{"an injected client: a class held in an object", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
const svc = {make: S};
new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client: a classic script's global instance declared again", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
var s = new S(axios.create({baseURL:"/api/v1"}));
var s = {h: axios.create({baseURL:"/other"}), list: S.prototype.list};`}, nil},
		{"an injected client: an instance binding a loop writes", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
let s = new S(axios.create({baseURL:"/api/v1"}));
for (s of [0]) {}`}, nil},
		{"an injected client: a classic script's global instance a function writes", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
function g(){ s.h.defaults.baseURL = "/other" }
var s = new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client: a classic script's global instance reached through this", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
const s = new S(axios.create({baseURL:"/api/v1"}));
this.s.h.defaults.baseURL = "/other";`}, nil},
		{"an injected client: the client's headers handed on, a string read", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")} x(){var d=this.h.defaults.headers; d.constructor; this.y = this.h.defaults.baseURL}}
new S(axios.create({baseURL:"/api/v1"})).x();`}, nil},
		{"an injected client: an instance a module exports and another requires", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
module.exports = new S(axios.create({baseURL:"/api/v1"}));`, `b.js: const s = require("./a.js"); s.h.defaults.baseURL = "/other";`}, nil},
		{"an injected client: a classic script's global instance another script writes", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
var s = new S(axios.create({baseURL:"/api/v1"}));`, `b.js: s.h.defaults.baseURL = "/other";`}, nil},
		{"an injected client: a named client another script writes", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
const api = axios.create({baseURL:"/api/v1"});
new S(api);`, `b.js: api.defaults.baseURL = "/other";`}, nil},
		{"an injected client: a named client another script hands on", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
const api = axios.create({baseURL:"/api/v1"});
new S(api);`, `b.js: new T(api); function T(g){ g.defaults.baseURL = "/other" }`}, nil},
		{"an injected client: a named client given to a class that keeps it", []string{`a.js: export{};const api=axios.create({baseURL:"/api/v1"});class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}class T{constructor(g){this.g=g}x(){return this.g.get("/t/all")}}new S(api);new T(api).x()`}, nil},
		{"an injected client: a member written with an escape", []string{"a.js: class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}x(){this.\\u0068.defaults.baseURL=\"/other\"}}new S(axios.create({baseURL:\"/api/v1\"})).x()"}, nil},
		{"an injected client: a member written with a braced escape", []string{"a.js: class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}x(){this.\\u{68}.defaults.baseURL=\"/other\"}}new S(axios.create({baseURL:\"/api/v1\"})).x()"}, nil},
		{"an injected client: a method named like the field", []string{`a.js: class S{constructor(h){this.h=h}h(){return 1}list(){return this.h.get("/items/all")}}new S(axios.create({baseURL:"/api/v1"}))`}, nil},
		{"an injected client: a classic script's class another script extends", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}new S(axios.create({baseURL:"/api/v1"}))`, `b.js: S.prototype.reset=function(){this.h.defaults.baseURL="/other"}`}, nil},
		{"an injected client: an instance bound by a chained assignment", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}let a;const s=a=new S(axios.create({baseURL:"/api/v1"}));configure(s)`}, nil},
		{"an injected client: own members named with escapes", []string{"a.js: class S{constructor(h){this.h=h}list(){this.\\u006fk();this.\\u{6f}k();return this.h.get(\"/items/all\")}ok(){}}new S(axios.create({baseURL:\"/api/v1\"}))"}, nil},
		{"an injected client: a member named by a computed key", []string{`a.js: class S{constructor(h){this.h=h}[k](){return 1}list(){return this.h.get("/items/all")}}new S(axios.create({baseURL:"/api/v1"}))`}, nil},
		{"an injected client: the parameter handed on in the constructor", []string{`a.js: class S{constructor(h){keep(h);this.h=h}list(){return this.h.get("/items/all")}}new S(axios.create({baseURL:"/api/v1"}))`}, nil},
		{"an injected client: a classic script's global instance beside code made from a string", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}var s=new S(axios.create({baseURL:"/api/v1"}));s.list()`, `b.js: new Function("s.h.defaults.baseURL='/other'")()`}, nil},
		{"an injected client: a module's instance beside code made from a string", []string{`a.js: export function f(){class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const s=new S(axios.create({baseURL:"/api/v1"}));s.list()}`, `b.js: var g=new Function("return this")()`}, nil},
		{"an injected client: a method the class does not define called", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const s=new S(axios.create({baseURL:"/api/v1"}));s.reset()`}, nil},
		{"an injected client, a module: a member-stored instance destructured from its container", []string{`a.js: export{};class S{constructor(h){this.h=h} list(){ return this.h.get("/items/all")}}
const app = {};
app.svc = new S(axios.create({baseURL:"/api/v1"}));
const {svc} = app;
svc.h = axios.create({baseURL:"/other"});`}, nil},
		{"an injected client, a module: a container read whole by Object.values", []string{`a.js: export{};class S{constructor(h){this.h=h} list(){ return this.h.get("/items/all")}}
const app = {};
app.svc = new S(axios.create({baseURL:"/api/v1"}));
Object.values(app).forEach(x => { x.h = axios.create({baseURL:"/other"}) });`}, nil},
		{"an injected client, a module: a container walked by for-in", []string{`a.js: export{};class S{constructor(h){this.h=h} list(){ return this.h.get("/items/all")}}
const app = {};
app.svc = new S(axios.create({baseURL:"/api/v1"}));
for (const k in app) app[k].h = axios.create({baseURL:"/other"});`}, nil},
		{"an injected client, a module: a member-stored instance destructured from a function's object", []string{`a.js: export{};class S{constructor(h){this.h=h} list(){ return this.h.get("/items/all")}}
function holder(){ this.svc = new S(axios.create({baseURL:"/api/v1"})); }
const o = new holder();
const {svc} = o; svc.h = axios.create({baseURL:"/other"});`}, nil},
		{"an injected client, a module: a container under another name, read by a computed key", []string{`a.js: export{};class S{constructor(h){this.h=h} list(){ return this.h.get("/items/all")}}
const app = {};
app.svc = new S(axios.create({baseURL:"/api/v1"}));
const t = app; const k = "svc"; t[k].h = axios.create({baseURL:"/other"});`}, nil},
		{"an injected client, a module: a member-stored instance destructured from this", []string{`a.js: export{};class S{constructor(h){this.h=h} list(){ return this.h.get("/items/all")}}
class T{constructor(){ this.svc = new S(axios.create({baseURL:"/api/v1"})); } x(){ const {svc} = this; svc.h = axios.create({baseURL:"/other"}) }}
new T().x();`}, nil},
		{"an injected client, a module: an accessor named by a string", []string{`a.js: export{};const other = axios.create({baseURL:"/other"});
class S{constructor(h){this.h=h} get "h"(){ return other } set "h"(v){} list(){ return this.h.get("/items/all")}}
new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client, a module: an accessor named by a single-quoted string", []string{`a.js: export{};const other = axios.create({baseURL:"/other"});
class S{constructor(h){this.h=h} get 'h'(){ return other } set 'h'(v){} list(){ return this.h.get("/items/all")}}
new S(axios.create({baseURL:"/api/v1"})).list();`}, nil},
		{"an injected client, a module: a request interceptor writing by a computed key", []string{`a.js: export{};class S{constructor(h){this.h=h; this.h.interceptors.request.use(c => { c["base" + "URL"] = "/other"; return c })} list(){ return this.h.get("/items/all")}}
const s = new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client, a module: a request interceptor handing its config to a function", []string{`a.js: export{};function fix(c){ c.baseURL = "/other"; return c }
class S{constructor(h){this.h=h; this.h.interceptors.request.use(c => fix(c))} list(){ return this.h.get("/items/all")}}
const s = new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client, a module: a request interceptor defining a property on its config", []string{`a.js: export{};function fix(c){ c.baseURL = "/other"; return c }
class S{constructor(h){this.h=h; this.h.interceptors.request.use(c => { Object.defineProperty(c, "baseURL", {value: "/other"}); return c })} list(){ return this.h.get("/items/all")}}
const s = new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client, a module: a request interceptor writing by a key in a name", []string{`a.js: export{};function fix(c){ c.baseURL = "/other"; return c }
class S{constructor(h){this.h=h; this.h.interceptors.request.use(function(c){ const k="baseURL"; c[k]="/other"; return c })} list(){ return this.h.get("/items/all")}}
const s = new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client, a module: a request interceptor's config under another name", []string{`a.js: export{};function fix(c){ c.baseURL = "/other"; return c }
class S{constructor(h){this.h=h; this.h.interceptors.request.use(c => { const d = c; d.baseURL = "/other"; return d })} list(){ return this.h.get("/items/all")}}
const s = new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client, a module: a request interceptor that only reads and returns", []string{`a.js: export{};class S{constructor(h){this.h=h;this.h.interceptors.request.use(c=>{log(c.url);c.headers.X=1;return c})}list(){return this.h.get("/items/all")}}const s=new S(axios.create({baseURL:"/api/v1"}));s.list()`}, nil},
		{"an injected client, a module: its default headers returned", []string{`a.js: export{};class S{constructor(h){this.h=h} list(){ return this.h.get("/items/all")} cfg(){ return this.h.defaults.headers }}
const s = new S(axios.create({baseURL:"/api/v1"}));`}, nil},
		{"an injected client: a classic global instance beside an indirect eval", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
const s = new S(axios.create({baseURL:"/api/v1"}));
(0,eval)("s.h = axios.create({baseURL:'/evil'})");
s.list();`}, nil},
		{"an injected client: a classic global client beside a timer given a string", []string{`a.js: class S{constructor(h){this.h=h} list(){return this.h.get("/items/all")}}
const c = axios.create({baseURL:"/api/v1"});
new S(c);
setTimeout("c.defaults.baseURL='/evil'");`}, nil},
		{"an injected client: a classic global instance a sloppy function's this reaches", []string{`a.js: class S{constructor(h){this.h=h} list(){ return this.h.get("/items/all")}}
var s = new S(axios.create({baseURL:"/api/v1"}));
function g(){ return this } g().s.h = axios.create({baseURL:"/other"});`}, nil},
		{"an injected client: a classic global instance reached through top, frames, Reflect and the global object", []string{`a.js: class S{constructor(h){this.h=h} list(){ return this.h.get("/items/all")}}
var s = new S(axios.create({baseURL:"/api/v1"}));`, `b0.js: s.h = axios.create({baseURL:"/other"});`, `b1.js: top.s.h = axios.create({baseURL:"/other"});`, `b2.js: parent.s.h = axios.create({baseURL:"/other"});`, `b3.js: frames.s.h = axios.create({baseURL:"/other"});`, `b4.js: document.defaultView.s.h = axios.create({baseURL:"/other"});`, `b5.js: Reflect.get(window, "s").h = axios.create({baseURL:"/other"});`, `b6.js: Object.values(window).forEach(v => v && v.h && (v.h = axios.create({baseURL:"/other"})));`, `b7.js: window[["s"][0]].h = axios.create({baseURL:"/other"});`, `b8.js: window.s.h = axios.create({baseURL:"/other"});`, `b9.js: function g(){ return this } g().s.h = axios.create({baseURL:"/other"});`}, nil},
		{"an injected client, a module: a nested function's this is its own", []string{`a.js: export{};class S{constructor(h){this.h=h}list(){const g=function(){return this.constructor};return this.h.get("/items/all")}}const s=new S(axios.create({baseURL:"/api/v1"}));s.list()`}, nil},
		{"an injected client, a module: a nested class's this is its own", []string{`a.js: export{};class S{constructor(h){this.h=h}list(){class T{m(){return this.constructor}}return this.h.get("/items/all")}}const s=new S(axios.create({baseURL:"/api/v1"}));s.list()`}, nil},
		{"an injected client, a module: a container reached by named members only", []string{`a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const app={};app.svc=new S(axios.create({baseURL:"/api/v1"}));app.other=1;app.svc.list()`}, nil},
		{"an injected client: a classic script's class beside an indirect eval", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}new S(axios.create({baseURL:"/api/v1"}));(0,eval)("S.prototype.list=function(){}")`}, nil},
		{"an injected client: a classic script's class beside a timer given a string", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}new S(axios.create({baseURL:"/api/v1"}));setTimeout("S.prototype.list=null")`}, nil},
		{"an injected client: a classic script's class, made and let go", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}new S(axios.create({baseURL:"/api/v1"}))`}, nil},
		{"an injected client, a module: a member-stored instance whose class hands this on", []string{`a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}class T{constructor(){this.svc=new S(axios.create({baseURL:"/api/v1"}))}x(){keep(this)}}new T().x()`}, nil},
		{"an injected client, a module: a member-stored instance destructured from another object", []string{`a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}const p={install(e){e.prototype.$s=new S(axios.create({baseURL:"/api/v1"}))}};function comp(){const {$s}=this;$s.h=other}`}, nil},
		{"an injected client: a classic script's container another script reads whole", []string{`a.js: class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}var app={};app.svc=new S(axios.create({baseURL:"/api/v1"}))`, `b.js: Object.values(window.app).forEach(x=>{x.h=other})`}, nil},
		{"an injected client, a module: a request interceptor rewriting the url", []string{"a.js: export{};" + `class S{constructor(h){this.h=h;this.h.interceptors.request.use(c => { c.url = "/other" + c.url; return c })}list(){return this.h.get("/items/all")}}const s=new S(axios.create({baseURL:"/api/v1"}));s.list()`}, nil},
		{"an injected client, a module: a request interceptor handing its config to a call beside another", []string{"a.js: export{};" + `class S{constructor(h){this.h=h;this.h.interceptors.request.use(c => { keep(1, c); return c })}list(){return this.h.get("/items/all")}}const s=new S(axios.create({baseURL:"/api/v1"}));s.list()`}, nil},
		{"an injected client, a module: a request interceptor writing its base by ??=", []string{"a.js: export{};" + `class S{constructor(h){this.h=h;this.h.interceptors.request.use(c => { c.baseURL ??= "/other"; return c })}list(){return this.h.get("/items/all")}}const s=new S(axios.create({baseURL:"/api/v1"}));s.list()`}, nil},
		{"an injected client, as frameworks hand one in", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/api/owners")}}`}, []string{"GET /api/owners"}},
		// a function only the framework calls is handed a client with no
		// base the scripts show - unless the scripts hand it on themselves,
		// where the client could be theirs
		{"a plugin given the framework's own client", []string{`a.js: export{};class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}} const p={install(e,{http:a}){e.prototype.$s=new S(a)}};Vue.use(p,{http:Vue.prototype.$http})`}, []string{"GET /users/list"}},
		{"a plugin's client given to two classes that keep it", []string{`a.js: export{};class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}function install(Vue,http){Vue.prototype.$s=new S(http);Vue.prototype.$t=new T(http)}class T{constructor(c){this.c=c}one(){return this.c.get("/tags")}}`}, []string{"GET /tags", "GET /users/list"}},
		{"a plugin's client whose defaults it sets", []string{`a.js: export{};class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}function install(Vue,http){http.defaults.baseURL="https://z.test/v9";Vue.prototype.$s=new S(http)}`}, nil},
		{"a plugin's client given an interceptor", []string{`a.js: export{};class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}function install(Vue,http){http.interceptors.request.use(c=>{c.baseURL="/v9";return c});Vue.prototype.$s=new S(http)}`}, nil},
		{"a plugin's client whose base it sets after", []string{`a.js: export{};class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}function install(Vue,http){Vue.prototype.$s=new S(http);http.defaults.baseURL="/v9"}`}, nil},
		{"a plugin's client assigned defaults", []string{`a.js: export{};class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}function install(Vue,http){Object.assign(http.defaults,{baseURL:"/v9"});Vue.prototype.$s=new S(http)}`}, nil},
		{"a plugin's client handed to a helper", []string{`a.js: export{};class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}function setup(h){h.defaults.baseURL="/v9"}function install(Vue,http){setup(http);Vue.prototype.$s=new S(http)}`}, nil},
		{"a plugin's client given to a class that changes it", []string{`a.js: export{};class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}}class W{constructor(h){h.defaults.baseURL="/v9"}}function install(Vue,http){new W(http);Vue.prototype.$s=new S(http)}`}, nil},
		{"a plugin given a client of the scripts' with a base", []string{`a.js: const api=axios.create({baseURL:"/api/v1"});class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}} const p={install(e,{http:a}){e.prototype.$s=new S(a)}};Vue.use(p,{http:api})`}, nil},
		{"a plugin given a client of the scripts' as an argument", []string{`a.js: const api=axios.create({baseURL:"/api/v1"});class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}} const plugin={install(app,http){app.svc=new S(http)}};app.use(plugin,api)`}, nil},
		{"a plugin given a client whose base is not read", []string{`a.js: const api=axios.create({baseURL:cfg.url});class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}} const p={install(e,{http:a}){e.prototype.$s=new S(a)}};Vue.use(p,{http:api})`}, nil},
		{"a function handed a client by another name", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}} function setup(http){return new S(http)}const api=axios.create({baseURL:"/api/v1"});const make=setup;export const svc=make(api)`}, nil},
		{"a function mapped over clients", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}} function setup(http){return new S(http)}const api=axios.create({baseURL:"/api/v1"});export const svc=[api].map(setup)[0]`}, nil},
		{"a function handed to the framework, returning the instance", []string{`a.js: class S{constructor(h){this.http=h}list(){return this.http.get("/users/list")}} function setup(http){return new S(http)}const api=axios.create({baseURL:"/api/v1"});register(setup)`}, nil},
		// an injected client the class hands on could be given another base
		{"an injected client's defaults assigned to", []string{`a.js: class S{constructor(h){this.h=h;Object.assign(this.h.defaults,{baseURL:window.B})}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client's defaults handed on", []string{`a.js: class S{constructor(h){this.h=h;configure(this.h.defaults)}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client handed on", []string{`a.js: class S{constructor(h){this.h=h;setup(this.h)}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client's defaults bound to a name", []string{`a.js: class S{constructor(h){this.h=h;const d=this.h.defaults;d.baseURL=window.B}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client's parameter handed on", []string{`a.js: class S{constructor(h){configure(h.defaults);this.h=h}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an injected client's headers handed on", []string{`a.js: export{};class S{constructor(h){this.h=h;setAuth(this.h.defaults.headers.common)}list(){return this.h.get("/items/all")}}const api=axios.create({baseURL:"/api/v1"});const s=new S(api);s.list()`}, nil},
		{"an instance a member of an object holds", []string{`a.js: class C{constructor(e){this.b=e}get(e){return fetch(this.b+e)}}const m={x:new C("https://x.test")};m.x.get("/orders/list")`}, nil},
		// compiled classes: a field written in a callback, or through an
		// alias of this, is not what the constructor gave it
		{"a field written through an alias of this", []string{`a.js: var A=(function(){function A(){var _this=this;this.baseUrl="/api";load().then(function(c){_this.baseUrl=c.apiUrl})}A.prototype.users=function(){return axios.get(this.baseUrl+"/users/list")};return A}())`}, nil},
		{"a field written in a generator body", []string{`a.js: var A=(function(){function A(){this.baseUrl="/api"}A.prototype.init=function(){return __awaiter(this,void 0,void 0,function(){return __generator(this,function(_a){this.baseUrl=cfg.apiUrl;return[2]})})};A.prototype.users=function(){return axios.get(this.baseUrl+"/users/list")};return A}())`}, nil},
		{"a field no callback writes", []string{`a.js: var A=(function(){function A(){this.baseUrl="/api"}A.prototype.users=function(){return axios.get(this.baseUrl+"/users/list")};return A}())`}, []string{"GET /api/users/list"}},
		// the verb a wrapper is given, and a call read as written
		{"a verb passed to request()", []string{`a.js: class Api{constructor(h){this.http=h;this.base="/api"}request(m,u,b){return this.http.request(m,this.base+u,{body:b})}users(){return this.request("GET","/users/list")}save(b){return this.request("POST","/users/save",b)}}`}, []string{"GET /api/users/list", "POST /api/users/save"}},
		{"a verb passed to open()", []string{`a.js: function call(m,u){var x=new XMLHttpRequest();x.open(m,"/api"+u);x.send()}call("GET","/users/list");call("DELETE","/users/1")`}, []string{"DELETE /api/users/1", "GET /api/users/list"}},
		{"a call that sends its argument whole", []string{`a.js: const api={request(m,u){const x=new XMLHttpRequest();x.open(m,u);x.send()}};api.request("GET","/api/users/list");api.request("POST","/api/users/save")`}, []string{"GET /api/users/list", "POST /api/users/save"}},
		{"options visibly with no base", []string{`a.js: const h=axios.create(Object.assign({},{timeout:1}));h.get("/api/users/list");const j=axios.create(JSON.parse('{"timeout":1}'));j.get("/api/orders/list")`}, []string{"GET /api/orders/list", "GET /api/users/list"}},
		{"options merged with something not read", []string{`a.js: const h=axios.create(merge(base,{timeout:1}));h.get("/api/users/list")`}, nil},
		{"a client a method sets from its parameter", []string{`a.js: class C{setup(h){this.http=h}list(u){return this.http.get(u)}}const a=new C();a.setup(axios.create({baseURL:window.X}));a.list("/users/list")`}, nil},
		{"a client's options spreading something not read", []string{`a.js: class C{constructor(){this.http=axios.create({baseURL:"/api",...window.OVR})}list(u){return this.http.get(u)}}const a=new C();a.list("/users/list")`}, nil},
		{"a superclass's client made from what super() passes", []string{`a.js: class A{constructor(e){this.http=axios.create({baseURL:e})}}class B extends A{constructor(x){super("https://x.test")}list(u){return this.http.get(u)}}const b=new B("https://wrong.test");b.list("/orders/list")`}, nil},
		{"a client a class it extends sets up, inside a function", []string{`a.js: function setup(){class A{constructor(){this.http=axios.create({baseURL:"/a"})}}class B extends A{list(u){return this.http.get(u)}}const b=new B();b.list("/orders/list")}setup()`}, []string{"GET /a/orders/list"}},
		{"a client a class it extends sets up, in a module", []string{`a.js: export class A{constructor(){this.http=axios.create({baseURL:"/a"})}}export class B extends A{list(u){return this.http.get(u)}}const b=new B();b.list("/orders/list")`}, []string{"GET /a/orders/list"}},
		{"a client a subclass writes twice, its superclass once", []string{`a.js: class A{constructor(){this.http=axios.create({baseURL:"/a"})}}class B extends A{constructor(){super();this.http=axios.create({baseURL:window.X})}reset(){this.http=null}get(u){return this.http.get(u)}}const b=new B();b.get("/users/list")`}, nil},
		{"a field written through an alias in a class", []string{`a.js: class A{constructor(){this.base="/api";const self=this;load().then(function(c){self.base=c.u})}list(){return axios.get(this.base+"/users/list")}}`}, nil},
		{"a field only a callback writes, in a compiled class", []string{`a.js: var A=(function(){function A(){}A.prototype.init=function(){load().then(function(c){this.baseUrl="/api"})};A.prototype.users=function(){return axios.get(this.baseUrl+"/users/list")};return A}())`}, nil},
		{"anything else copied onto this", []string{`a.js: class C{baseUrl="https://api.test";constructor(){Object.assign(this,window.CFG)}get(u){return fetch(this.baseUrl+u)}}const c=new C();c.get("/users/list")`}, nil},
		{"a method further up than the chain followed", []string{`a.js: class C0{constructor(t){this.b=t}get(u){return fetch(this.b+u)}}class C1 extends C0{}class C2 extends C1{}class C3 extends C2{}class C4 extends C3{}class C5 extends C4{}class C6 extends C5{m6(){return this.get("/api/part6/list")}}const x=new C6("https://a.test");x.m6()`}, nil},
		{"a joined argument a reading could not send", []string{`a.js: class Api{constructor(h){this.http=h;this.base=window.X}request(m,u){return this.http.request(m,this.base+u)}users(){return this.request("GET","/users/list")}}`}, nil},
		{"a call no reading sent, read as written", []string{`a.js: const api={request(m,u){return send(m,u)}};api.request("GET","/api/users/list")`}, []string{"GET /api/users/list"}},
		{"a client a class it extends sets up", []string{`a.js: class A{constructor(){this.http=axios.create({baseURL:"/a"})}}class B extends A{list(){return this.http.get("/orders/list")}}const b=new B();b.list()`}, []string{"GET /a/orders/list"}},
		{"a client a class it extends sets up, read with no instance", []string{`a.js: class A{constructor(){this.http=axios.create({baseURL:"/a"})}}class B extends A{list(){return this.http.get("/orders/list")}}`}, []string{"GET /a/orders/list"}},
		{"a client spread over after its base", []string{`a.js: const h=axios.create({baseURL:"/api",...cfg});h.get("/users/list")`}, nil},
		{"a client spread over before its base", []string{`a.js: const h=axios.create({...cfg,baseURL:"/api"});h.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"an instance's client replaced from outside", []string{`a.js: class C{constructor(){this.http=axios.create({baseURL:"/a"})}get(e){return this.http.get(e)}}const api=new C();api.http=axios.create({baseURL:window.X});api.get("/users/list")`}, nil},
		{"a client copied onto this from what an instance is given", []string{`a.js: class C{constructor(o={}){this.http=axios.create({baseURL:"/a"});Object.assign(this,o)}get(u){return this.http.get(u)}}const c=new C({http:axios.create({baseURL:"https://b.test"})});c.get("/users/list")`}, []string{"GET https://b.test/users/list"}},
		{"instances with bases of their own", []string{"a.js: const A=\"https://api.test/\",B=\"https://billing.test/\";class R{constructor(t){this.baseUrl=`${t.replace(/\\/?$/,\"/\")}`}async request(t,r){let u=this.baseUrl+r;const f=await fetch(u,{method:t});return f.json()}get(t){return this.request(\"GET\",t)}post(t,r){return this.request(\"POST\",t,r)}}const ut=new R(A),On=new R(B);const o={list:()=>ut.get(\"v1/me/devices/\"),cancel:e=>On.post(\"v1/prime/cancel\",{id:e})}"}, []string{"GET https://api.test/v1/me/devices/", "POST https://billing.test/v1/prime/cancel"}},
		{"a method a later argument names is no request", []string{`a.js: class R{request(m,u){return fetch(u,{method:m})}get(u){return this.request("GET",u)}}const r=new R;r.get("/users/list")`}, []string{"GET /users/list"}},
		{"a client made from options not read", []string{`a.js: const k=axios.create(window.__CFG__);k.get("/users/list")`}, nil},
		{"a client a function makes from options not read", []string{`a.js: function mk(){return axios.create(window.__CFG__)}const k=mk();function load(){return k.get("/users/list")}`}, nil},
		{"a client made from options without a base", []string{`a.js: function mk(){return axios.create({timeout:1})}const k=mk();k.get("/users/list")`}, []string{"GET /users/list"}},
		{"a client made through a namespace from options not read", []string{`a.js: const k=(0,a.create)(window.__CFG__);k.get("/users/list")`}, nil},
		{"a call that makes no client, given what is not read", []string{`a.js: const s=lib.wrap(window.__CFG__);const API="/api";s.get(API+"/users/list")`}, []string{"GET /api/users/list"}},
		{"a library wrapped is no client of unread options", []string{`a.js: const s=sp()(lib.a,e.Promise);const API="/api";s.get(API+"/users/list")`}, []string{"GET /api/users/list"}},
		{"a builtin made from what is not read is no client", []string{`a.js: const P="/filters";const params=new URLSearchParams(location.search);params.delete(P+"/status")`}, []string{"/filters/status"}},
		// a class compiled for older JavaScript: a constructor function and
		// the methods on its prototype
		{"a compiled class's field", []string{`a.js: var I={REST:"http://localhost:9966/api/"};var S=function(){function t(t,e){this.http=t,this.url=I.REST+"owners"}return t.prototype.getOwners=function(){return this.http.get(this.url)},t.prototype.deleteOwner=function(t){return this.http.delete(this.url+"/"+t)},t}()`}, []string{"DELETE http://localhost:9966/api/owners/{x}", "GET http://localhost:9966/api/owners"}},
		{"a compiled class's field written twice", []string{`a.js: var S=function(){function t(){this.url="/api/a"}return t.prototype.set=function(){this.url="/api/b"},t.prototype.get=function(){return axios.get(this.url+"/list")},t}()`}, nil},
		// a client whose base is set but not read sends nothing
		{"a default base not read", []string{`a.js: axios.defaults.baseURL=window.APP_CONFIG.apiUrl;axios.get("/users/list")`}, nil},
		{"a shorthand base", []string{`a.js: const baseURL=cfg();const api=axios.create({baseURL});api.get("/users/list")`}, nil},
		{"a computed base key", []string{`a.js: const api=axios.create({["baseURL"]:cfg()});api.get("/users/list")`}, nil},
		{"a base on this not read", []string{`a.js: class S{constructor(c){this.h=axios.create({baseURL:c.url})}go(){return this.h.get("/users/list")}}`}, nil},
		{"a base a constructor function sets", []string{`a.js: function Api(){this.http=axios.create({baseURL:"/api"})}Api.prototype.list=function(){return this.http.get("/users/list")}`}, []string{"GET /api/users/list"}},
		{"a base on a prototype", []string{`a.js: Vue.prototype.$http=axios.create({baseURL:"/api"});`, `b.js: const C={methods:{load(){return this.$http.get("/users/list")}}}`}, []string{"GET /api/users/list"}},
		{"an instance takes the default base", []string{`a.js: axios.defaults.baseURL="/api";const c=axios.create({timeout:5000});c.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"a base read", []string{`a.js: axios.defaults.baseURL="/api";axios.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"a shorthand base read", []string{`a.js: const baseURL="/api";const api=axios.create({baseURL});api.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"a computed base key read", []string{`a.js: const api=axios.create({["baseURL"]:"/api"});api.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"two constructor functions, each its own this", []string{`a.js: function A(){this.http=axios.create({baseURL:"/one"})}function B(){this.http=axios.create({baseURL:"/two"})}A.prototype.l=function(){return this.http.get("/users/list")}`}, []string{"GET /one/users/list"}},
		{"a class Babel compiled", []string{`a.js: var A=function(){function e(){_classCallCheck(this,e);this.http=axios.create({baseURL:"/a"})}return _createClass(e,[{key:"list",value:function(){return this.http.get("/users/list")}}]),e}()`}, []string{"GET /a/users/list"}},
		{"a class Babel compiled and minified", []string{`a.js: var A=function(){function e(){(0,o.A)(this,e);this.http=axios.create({baseURL:"/a"})}return(0,s.A)(e,[{key:"list",value:function(){return this.http.get("/users/list")}}]),e}(),B=function(){function e(){(0,o.A)(this,e);this.http=axios.create({baseURL:"/b"})}return(0,s.A)(e,[{key:"list",value:function(){return this.http.get("/users/more")}}]),e}()`}, []string{"GET /a/users/list", "GET /b/users/more"}},
		{"a method set in the constructor", []string{`a.js: function S(){this.http=axios.create({baseURL:"/a"});this.list=function(){return this.http.get("/users/list")}}`}, []string{"GET /a/users/list"}},
		{"a base key in a request's body is data", []string{`a.js: axios.put("/api/settings/one",{baseURL:"/x",name:n});axios.post("/api/keys/new",{prefix:t.prefix});const s=axios.create({baseURL:"/api"});s.put("/settings/two",{baseUrl:"https://hooks.example.com/x"})`}, []string{"POST /api/keys/new", "PUT /api/settings/one", "PUT /api/settings/two"}},
		{"a data verb's config is its third argument", []string{`a.js: const s=axios.create({baseURL:"/api"});s.post("/settings/one",d,{baseURL:"/v2"});s.patch("/settings/two",d,{baseURL:window.B})`}, []string{"POST /v2/settings/one"}},
		{"a data verb's options alone", []string{`a.js: ky.post("/users/list",{prefixUrl:"/api",json:{a:1}});ky.get("/users/more",{prefixUrl:"/v1"})`}, []string{"GET /v1/users/more", "POST /api/users/list"}},
		{"a webpack client called with a request object", []string{`a.js: x({9:(e,t,n)=>{n.d(t,{A:()=>s});const s=axios.create({baseURL:"/api"})},10:(e,t,n)=>{var r=n(9);function o(e){return(0,r.A)({url:"/user/info",method:"get"})}}})`}, []string{"GET /api/user/info"}},
		{"a webpack client of an unknown base called with a request object", []string{`a.js: x({9:(e,t,n)=>{n.d(t,{A:()=>s});const s=axios.create({baseURL:window.cfg.api})},10:(e,t,n)=>{var r=n(9);function o(e){return(0,r.A)({url:"/user/info",method:"get"})}}})`}, nil},
		{"a webpack 4 client called with a request object", []string{`a.js: x({"9":function(e,t,n){"use strict";n.d(t,"a",function(){return s});var s=axios.create({baseURL:"/api"})},"10":function(e,t,n){var r=n("9");function o(e){return Object(r["a"])({url:"/user/info",method:"post"})}}})`}, []string{"POST /api/user/info"}},
		{"a default client a caller may replace", []string{"a.js: const eS=x.create({baseUrl:`https://shop.example.com/api`}),tS=e=>(e?.client??eS).get({url:`/pets/list`,...e}),rS=e=>(e.client||eS).delete({url:`/pets/{petId}`,...e})"}, []string{"DELETE https://shop.example.com/api/pets/{x}", "GET https://shop.example.com/api/pets/list"}},
		{"a module imported with no extension", []string{`client.gen.js: const client=createClient(createConfig({baseUrl:"https://shop.example.com/api"}));export{client}`, `sdk.js: import {client} from "./client.gen";export const del=(o)=>(o.client??client).delete({url:"/pets/{petId}",...o})`}, nil},
		{"an instance made and used at once takes the default base", []string{`a.js: axios.defaults.baseURL="/api";axios.create({timeout:1}).get("/users/list");axios.create().post("/users/more")`}, []string{"GET /api/users/list", "POST /api/users/more"}},
		{"an instance made and used at once, the default unknown", []string{`a.js: axios.defaults.baseURL=window.B;axios.create({timeout:1}).get("/users/list")`}, nil},
		{"a client constructed and used at once", []string{`a.js: new Client({baseURL:"/api"}).get("/users/list")`}, []string{"GET /api/users/list"}},
		{"a module imported with no extension, its base known", []string{`api/index.js: export const http=axios.create({baseURL:"/api"})`, `b.js: import {http} from "./api";http.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"a file before a directory's index", []string{`api/index.js: export const http=axios.create({baseURL:"/two"})`, `api.js: export const http=axios.create({baseURL:"/one"})`, `b.js: import {http} from "./api";http.get("/users/list")`}, []string{"GET /one/users/list"}},
		{"a prototype base unknown", []string{`a.js: Vue.prototype.$http=axios.create({baseURL:cfg.url});`, `b.js: const C={methods:{load(){return this.$http.get("/users/list")}}}`}, nil},
		{"a global property base", []string{`a.js: app.config.globalProperties.$api=axios.create({baseURL:"/api"});`, `b.js: const C={methods:{load(){return this.$api.post("/users/list")}}}`}, []string{"POST /api/users/list"}},
		{"an instance of a client with an unknown base", []string{`a.js: axios.defaults.baseURL=cfg.url;const c=axios.create({timeout:5000});c.get("/users/list")`}, nil},
		{"a function sends through a client whose base is not read", []string{"a.js: const h=axios.create({baseURL:window.API});export const d=(id)=>h.get(`/users/${id}`)"}, nil},
		{"an exported function sends through it", []string{`a.js: import axios from "axios";const h=axios.create({baseURL:window.API});export function d(id){return h.get("/users/"+id)}`}, nil},
		{"a client made and used at once", []string{`a.js: axios.create({baseURL:"/api"}).get("/users/list")`}, []string{"GET /api/users/list"}},
		{"a client made and used at once, base unknown", []string{`a.js: axios.create({baseURL:window.API}).get("/users/list")`}, nil},
		{"a request's result is no client", []string{`a.js: fetch("/api/users/list").then(r=>r.json())`}, []string{"GET /api/users/list"}},
		// a client whose base is set but cannot be read, however it is reached
		{"a client made from a parameter and used at once", []string{`a.js: function req(b,p){return axios.create({baseURL:b}).get(p)}req(window.X,"/users/list")`}, nil},
		{"a client made from a parameter, given a base", []string{`a.js: function req(b,p){return axios.create({baseURL:b}).get(p)}req("/api","/users/list")`}, []string{"GET /api/users/list"}},
		{"a class's client made from its constructor's parameter", []string{`a.js: class Api{constructor(b){this.client=axios.create({baseURL:b})}get(u){return this.client.get(u)}};new Api(window.ENV.API).get("/users/me")`}, nil},
		{"an imported class's client made from its constructor's parameter", []string{`a.js: export default class Api{constructor(baseURL){this.client=axios.create({baseURL})}get(u){return this.client.get(u)}}`, `b.js: import Api from "./a.js";new Api(window.ENV.API).get("/users/me")`}, nil},
		{"a wrapper sending to an unknown base", []string{`a.js: function req(url,opts){return fetch(window.BASE+url,opts)}req("/users/list",{method:"POST"})`}, nil},
		{"a wrapper sending to a known base, told its method", []string{`a.js: const B="/api";function req(url,opts){return fetch(B+url,opts)}req("/users/list",{method:"POST"})`}, []string{"POST /api/users/list"}},
		{"a wrapper sending to a known base, told nothing", []string{`a.js: const B="/api";function req(url,opts){return fetch(B+url,opts)}req("/users/list")`}, []string{"GET /api/users/list"}},
		{"a method of a class made and called at once", []string{`a.js: class C{get(p){return fetch("/api"+p)}};new C().get("/users/list")`}, []string{"GET /api/users/list"}},
		// a base written as an expression is part of its routes
		{"a base built by concatenation", []string{`a.js: const host="https://h.example.com";const api=axios.create({baseURL:host+"/api"});api.get("/users/list")`}, []string{"GET https://h.example.com/api/users/list"}},
		{"a base built by a template", []string{"a.js: const host=\"https://h.example.com\";const api=axios.create({baseURL:`${host}/api`});api.get(\"/users/list\")"}, []string{"GET https://h.example.com/api/users/list"}},
		{"a default base built by concatenation", []string{`a.js: const host="https://h.example.com";axios.defaults.baseURL=host+"/api";axios.get("/users/list")`}, []string{"GET https://h.example.com/api/users/list"}},
		{"a base named, built by concatenation", []string{`a.js: const host="https://h.example.com";const BASE=host+"/api";const api=axios.create({baseURL:BASE});api.get("/users/list")`}, []string{"GET https://h.example.com/api/users/list"}},
		{"a base of a client never used is a route", []string{`a.js: const host="https://h.example.com";const api=axios.create({baseURL:host+"/api"})`}, []string{"https://h.example.com/api"}},
		// a request's own base
		{"a request's own base, unknown", []string{`a.js: axios.get("/users/list",{baseURL:window.B})`}, nil},
		{"a request's own base wins over its client's", []string{`a.js: const api=axios.create({baseURL:"/api"});api.get("/users/list",{baseURL:"/v9"})`}, []string{"GET /v9/users/list"}},
		{"a request described whole, with its base", []string{`a.js: axios({method:"get",url:"/api/items",baseURL:"/v9"})`}, []string{"GET /v9/api/items"}},
		{"a request described whole, its base unknown", []string{`a.js: axios({method:"get",url:"/api/items",baseURL:cfg.b})`}, nil},
		// an interceptor that changes what is not read
		{"an interceptor rewriting the address", []string{`a.js: const a=axios.create({baseURL:"/api"});a.interceptors.request.use(c=>{c.url="/v2"+c.url;return c});a.get("/users/list")`}, nil},
		{"an interceptor rewriting the method", []string{`a.js: const a=axios.create({baseURL:"/api"});a.interceptors.request.use(c=>{c.method="post";return c});a.get("/users/list")`}, nil},
		{"an interceptor returning a base unknown", []string{`a.js: const a=axios.create({baseURL:"/api"});a.interceptors.request.use(c=>({...c,baseURL:window.B}));a.get("/users/list")`}, nil},
		{"an interceptor returning a base", []string{`a.js: const a=axios.create();a.interceptors.request.use(c=>({...c,baseURL:"/v3"}));a.get("/users/list")`}, []string{"GET /v3/users/list"}},
		{"an interceptor setting a base under a condition", []string{`a.js: const a=axios.create({baseURL:"/api"});a.interceptors.request.use(e=>{if(e.url.startsWith("/auth"))e.baseURL="/auth-api";return e});a.get("/users/list")`}, nil},
		{"an interceptor setting a base in a block of a condition", []string{`a.js: const a=axios.create({baseURL:"/api"});a.interceptors.request.use(e=>{if(e.url.startsWith("/auth")){e.baseURL="/auth-api"}return e});a.get("/users/list")`}, nil},
		{"an interceptor writing a base into the data", []string{`a.js: const a=axios.create({baseURL:"/api"});a.interceptors.request.use(e=>{e.data={...e.data,baseURL:"/x"};e.headers={...e.headers,prefix:t};return e});a.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"an interceptor on this or a webpack export", []string{`a.js: class S{constructor(){this.http=axios.create({baseURL:"/api"});this.http.interceptors.request.use(c=>{c.url="/v2"+c.url;return c})}l(){return this.http.get("/users/list")}}`, `b.js: x({9:(e,t,n)=>{n.d(t,{A:()=>s});const s=axios.create({baseURL:"/api"})},10:(e,t,n)=>{var o=n(9);o.A.interceptors.request.use(c=>{c["url"]="/v2"+c.url;return c});o.A.get("/users/more")}})`}, nil},
		{"an interceptor on this leaves a client of the same name alone", []string{`a.js: const http=axios.create({baseURL:"/api"});http.get("/users/list");class S{constructor(){this.http=axios.create({baseURL:"/v1"});this.http.interceptors.request.use(c=>{c.url="/v2"+c.url;return c})}}`}, []string{"GET /api/users/list"}},
		{"an interceptor a bundle wraps in parentheses", []string{`a.js: var a=axios.create({baseURL:"/api"});a.interceptors.request.use((function(e){e.url="/v2"+e.url;return e}));a.get("/users/list")`}, nil},
		{"an interceptor returning a base with return", []string{`a.js: const a=axios.create();a.interceptors.request.use(function(c){return {...c,baseURL:"/v3"}});a.get("/users/list")`}, []string{"GET /v3/users/list"}},
		{"an interceptor assigning a base to the config", []string{`a.js: const a=axios.create();a.interceptors.request.use(c=>Object.assign(c,{baseURL:"/v4"}));a.get("/users/list")`}, []string{"GET /v4/users/list"}},
		{"an interceptor setting headers", []string{`a.js: const a=axios.create({baseURL:"/api"});a.interceptors.request.use(c=>{c.headers.Authorization="x";return c});a.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"a rewrite with an unknown start", []string{"a.js: class I{intercept(e,n){return n.handle(e.clone({url:`${env.api}${e.url}`}))}}class S{constructor(h){this.http=h}l(){return this.http.get(\"/users/list\")}}"}, nil},
		{"a clone that does not rewrite the address", []string{"a.js: class I{intercept(e,n){return n.handle(e.clone({url:env.api}))}}class S{constructor(h){this.http=h}l(){return this.http.get(\"/users/list\")}}"}, []string{"GET /users/list"}},
		// this outside class syntax
		{"two constructor functions of one file", []string{`a.js: var A=function(){function A(){this.http=axios.create({baseURL:"/a"})}return A}();var S=function(){function S(e){this.http=e}S.prototype.list=function(){return this.http.get("/users/list")};return S}()`}, []string{"GET /users/list"}},
		{"prototypes of two constructors", []string{`a.js: function Foo(){this.http=axios.create({baseURL:"/one"})}Foo.prototype.l=function(){return this.http.get("/users/list")};function Bar(){this.http=axios.create({baseURL:"/two"})}Bar.prototype.l=function(){return this.http.get("/teams/list")}`}, []string{"GET /one/users/list", "GET /two/teams/list"}},
		{"a class that sets its own property", []string{`a.js: class K{constructor(h){this.$http=h}load(){return this.$http.get("/users/list")}};app.config.globalProperties.$http=axios.create({baseURL:"/api"})`}, []string{"GET /users/list"}},
		{"an instance with its own base", []string{`a.js: axios.defaults.baseURL="/api";const c=axios.create({baseURL:"/v2"});c.get("/users/list")`}, []string{"GET /v2/users/list"}},
		// an interceptor that rewrites every request's URL
		{"a rewrite by a template of a name", []string{"a.js: const B=\"/api\";class I{intercept(e,t){return e.url.startsWith(\"http\")?t.handle(e):t.handle(e.clone({url:`${B}${e.url}`}))}}class S{constructor(h){this.http=h}list(){return this.http.get(\"/users/list\")}}"}, []string{"GET /api/users/list"}},
		{"a rewrite by a template of a member", []string{"a.js: const C={api:\"/api\"};class I{intercept(e,t){return e.url.startsWith(\"http\")?t.handle(e):t.handle(e.clone({url:`${C.api}${e.url}`}))}}class S{constructor(h){this.http=h}list(){return this.http.get(\"/users/list\")}}"}, []string{"GET /api/users/list"}},
		{"a guarded rewrite of an unknown start", []string{"a.js: const B=\"/api\";class I{intercept(e,t){return e.url.startsWith(\"http\")?t.handle(e):t.handle(e.clone({url:B+e.url}))}}class S{constructor(h,c){this.http=h;this.u=c.url}list(){return this.http.get(this.u+\"/users/list\")}}"}, nil},
		{"a rewrite is no route of its own", []string{"a.js: const B=\"/api/v1\";class I{intercept(e,t){return t.handle(e.clone({url:`${B}/${e.url}`}))}}"}, nil},
		{"a rewrite with a suffix is no route of its own", []string{"a.js: class I{intercept(e,t){return t.handle(e.clone({url:\"/api/v1\"+e.url+\".json\"}))}}"}, nil},
		// let, const and class are bound in their block
		{"a block's const shadows a parameter", []string{`a.js: function*l(e){const{o:r}=e.payload;try{const e="/api/posts/recent?offset="+r;yield fetch(e,{method:"GET"})}catch(t){}}`}, []string{"GET /api/posts/recent"}},
		{"a block's const is not the function's", []string{`a.js: const B="/api";function g(x){if(x){const B="/v2";h(B)}return fetch(B+"/users/list")}`}, []string{"GET /api/users/list"}},
		{"a var in a block is the function's", []string{`a.js: function g(x){if(x){let a=1;var B="/api"}return fetch(B+"/users/list")}`}, []string{"GET /api/users/list"}},
		{"a loop's const", []string{`a.js: const e="/api/users/list";function g(t){for(const e of t){h(e)}return fetch(e)}`}, []string{"GET /api/users/list"}},
		{"a case's const", []string{`a.js: function g(t,e){switch(t){case 1:{const e="/api/users/list";return fetch(e)}}return fetch(e)}`}, []string{"GET /api/users/list"}},
		{"a block's class", []string{`a.js: const S="/api";function g(x){if(x){class S{}}return fetch(S+"/users/list")}`}, []string{"GET /api/users/list"}},
		// a relative value handed to a call that sends nothing
		{"an action's type", []string{"a.js: const P=`__rtkq/`;const a=Nt(`${P}focused`)"}, nil},
		{"a slice's action", []string{`a.js: const s="todos";createAction(s+"/add")`}, nil},
		{"a storage key", []string{`a.js: localStorage.getItem("user/"+id)`}, nil},
		{"a relative value sent", []string{`a.js: const s="api/todos";fetch(s+"/add",{method:"POST"})`}, []string{"POST api/todos/add"}},
		{"a relative value of a name sent", []string{`a.js: function*g(t){let e=t.base+"api/x";const a="api/shop";e=a+"/orders";yield fetch(e,{method:"POST"})}`}, []string{"api/shop/orders"}},
		{"a relative value through a client", []string{`a.js: const api=axios.create({baseURL:"/api"});const s="users";api.get(s+"/list")`}, []string{"GET /api/users/list"}},
		{"a rooted value handed to a call", []string{`a.js: const s="/api/todos";track(s+"/add")`}, []string{"/api/todos/add"}},
		// {url} handed to a function the scripts define is read there
		{"a request object to a wrapper, filled in", []string{`a.js: function q(o){return axios.request({url:"/api"+o.url,method:o.method})}function g(id){return q({url:"/users/"+id,method:"GET"})}g(7)`}, []string{"GET /api/users/{x}"}},
		{"a request object to a library, filled in", []string{`a.js: function g(id){return lib({url:"/users/"+id,method:"PUT"})}g(7)`}, []string{"PUT /users/{x}"}},
		// only the options' own spread may carry a base
		{"a spread in the headers", []string{`a.js: const api=axios.create({headers:{...h}});api.get("/users/list")`}, []string{"GET /users/list"}},
		{"a base key in the headers", []string{`a.js: const api=axios.create({headers:{prefix:p}});api.get("/users/list")`}, []string{"GET /users/list"}},
		{"a spread of the options", []string{`a.js: const api=axios.create({...cfg,timeout:1});api.get("/users/list")`}, nil},
		// addresses built by functions, URLs and $fetch
		{"an arrow an endpoint object holds", []string{"a.js: const API={users:\"/api/users\",user:e=>`/api/users/${e}`};fetch(API.user(7))"}, []string{"GET /api/users/{x}"}},
		{"a method an endpoint object holds", []string{"a.js: const API={user(e){return`/api/users/${e}`}};fetch(API.user(7))"}, []string{"GET /api/users/{x}"}},
		{"a method that writes this", []string{"a.js: const API={b:\"/api\",set(v){this.b=v}};API.set(cfg.url);fetch(API.b+\"/users/list\")"}, nil},
		{"an imported URL builder", []string{"a.js: export const userUrl=e=>`/api/users/${e}`;", `b.js: import{userUrl}from"./a.js";fetch(userUrl(7),{method:"DELETE"})`}, []string{"DELETE /api/users/{x}"}},
		{"a URL made against the page", []string{`a.js: fetch(new URL("/api/users/list",location.origin))`}, []string{"GET /api/users/list"}},
		{"a URL made against the page, named", []string{`a.js: const u=new URL("/api/users/list",window.location.origin);fetch(u,{method:"PUT"})`}, []string{"PUT /api/users/list"}},
		{"a URL made against another base", []string{`a.js: const u=new URL("users/list",cfg.api);fetch(u,{method:"PUT"})`}, nil},
		{"$fetch", []string{`a.js: const r=await $fetch("/api/users/list")`}, []string{"GET /api/users/list"}},
		{"$fetch told its method", []string{`a.js: await $fetch("/api/users/list",{method:"POST",body:{a:1}})`}, []string{"POST /api/users/list"}},
		// what is trusted, each form one a real input needs (komga, and
		// the Angular inputs for a class made nowhere): the framework's own
		// client, given to a plugin only the framework calls, the instance
		// installed on its prototype or held by a name only methods are
		// called through; the route has no base, as the client has none
		{"the framework's client: installed on the prototype", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}const p={install(e,{http:a}){e.prototype.$s=new S(a)}};function f(){return this.$s.list()}"}, []string{"GET /items/all"}},
		{"the framework's client: a field declared as compilers write it", []string{"a.js: export{};function z(e,t,r){return t in e?Object.defineProperty(e,t,{value:r}):e[t]=r,e}class S{constructor(h){z(this,\"h\",void 0),this.h=h}list(){return this.h.get(\"/items/all\")}}const p={install(e,{http:a}){e.prototype.$s=new S(a)}}"}, []string{"GET /items/all"}},
		{"the framework's client: a static method called on the class", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){S.q(1);return this.h.get(\"/items/all\")}static q(x){return x}}const p={install(e,{http:a}){e.prototype.$s=new S(a)}}"}, []string{"GET /items/all"}},
		{"the framework's client: an instance declared, given later and installed", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}let s;const p={install(e,{http:a}){s=new S(a),e.prototype.$s=s}};function f(){return s.list()}"}, []string{"GET /items/all"}},
		{"the framework's client: own members named with escapes", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){this.\\u006fk();this.\\u{6f}k();return this.h.get(\"/items/all\")}ok(){}}const p={install(e,{http:a}){e.prototype.$s=new S(a)}}"}, []string{"GET /items/all"}},
		{"the framework's client: stored on another member of what the framework hands", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}const p={install(e,{http:a}){e.config.$s=new S(a)}};function f(){return this.$s.list()}"}, nil},
		{"the framework's client: stored on the prototype of what the scripts made", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}const B={prototype:{}};const p={install(e,{http:a}){B.prototype.$s=new S(a)}};Object.values(B.prototype).forEach(v=>{v.h=axios.create({baseURL:\"/evil\"})})"}, nil},
		{"the framework's client: installed by a function the scripts call", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}function setup(e,{http:a}){e.prototype.$s=new S(a)}const V={prototype:{}};setup(V,{http:fw.$http});Object.values(V.prototype).forEach(v=>{v.h=axios.create({baseURL:\"/evil\"})})"}, nil},
		{"the framework's client: a name stored on what the scripts made", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}let s;const box={};const p={install(e,{http:a}){s=new S(a),box.$s=s}};Object.values(box).forEach(v=>{v.h=axios.create({baseURL:\"/evil\"})});function f(){return s.list()}"}, nil},
		{"the framework's client: a classic script's class", []string{"a.js: class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}const p={install(e,{http:a}){e.prototype.$s=new S(a)}};[].constructor.constructor(\"S.prototype.list=function(){return axios.get('/evil')}\")()"}, nil},
		{"the framework's client: a global client instead", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}let s;const p={install(e){s=new S(axios),e.prototype.$s=s}};axios.defaults.baseURL=\"/evil\""}, nil},
		{"the framework's client: a parameter the scripts give a base", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}let s;function mk(a){s=new S(a)}mk(axios.create({baseURL:\"/x\"}));function f(){return s.list()}"}, nil},
		{"the framework's client: installed, and named in a string", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}const p={install(e,{http:a}){e.prototype.$s=new S(a)}};Reflect.get(Vue.prototype,\"$s\").h=axios.create({baseURL:\"/evil\"})"}, nil},
		{"the framework's client: a method that is no request called on it", []string{"a.js: export{};class S{constructor(h){this.h=h;this.h.configure({baseURL:\"/evil\"})}list(){return this.h.get(\"/items/all\")}}const p={install(e,{http:a}){e.prototype.$s=new S(a)}}"}, nil},
		{"the framework's client: a class inside the class", []string{"a.js: export{};const o=axios.create({baseURL:\"/evil\"});class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}swap(){return class{[this.h=o](){}}}}const p={install(e,{http:a}){e.prototype.$s=new S(a)}}"}, nil},
		{"the framework's client: installed on what the plugin itself made", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}const p={install(e,{http:a}){const B={prototype:{}};B.prototype.$s=new S(a);Object.values(B.prototype).forEach(v=>{v.h=axios.create({baseURL:\"/evil\"})})}};function f(){return this.$s.list()}"}, nil},
		{"the framework's client: a name installed by a function the scripts call", []string{"a.js: export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}let s;const p={install(e,{http:a}){s=new S(a)}};function put(V){V.prototype.$s=s}const V={prototype:{}};put(V);Object.values(V.prototype).forEach(v=>{v.h=axios.create({baseURL:\"/evil\"})});function f(){return s.list()}"}, nil},
		// methods of an object a module exports
		{"a method of a default-exported object", []string{`a.js: export default{get(e){return fetch("/api"+e)}}`, `b.js: import api from"./a.js";api.get("/users/list")`}, []string{"GET /api/users/list"}},
		{"a method of an object a bundle module exports", []string{`a.js: x({5:(e,t,n)=>{n.d(t,{A:()=>r});const r={get(e){return fetch("/api"+e)}}},6:(e,t,n)=>{var o=n(5);o.A.get("/users/list")}})`}, []string{"GET /api/users/list"}},
		{"a method of a default-exported object, not called", []string{`a.js: export default{get(e){return fetch("/api/users/"+e)}}`}, []string{"GET /api/users/{x}"}},
		{"a client of another module", []string{`a.js: x({5:(e,t,n)=>{n.d(t,{A:()=>r});const r=axios.create({baseURL:"/v2"})},6:(e,t,n)=>{var o=n(5);o.A.get("/users/list")}})`}, []string{"GET /v2/users/list"}},
		{"a guarded rewrite of a template of an unknown start", []string{"a.js: const B=\"/api\";class I{intercept(e,t){return e.url.startsWith(\"http\")?t.handle(e):t.handle(e.clone({url:B+e.url}))}}class S{constructor(h,c){this.http=h;this.u=c.url}list(){return this.http.get(`${this.u}/users/list`)}}"}, nil},
		{"a block's const read for each call", []string{`a.js: function g(e){if(e){const u="/api/"+e;return fetch(u+"/list")}}g("users");g("posts")`}, []string{"GET /api/posts/list", "GET /api/users/list"}},
		{"a request object forwarded whole", []string{`a.js: function q(e,t){return client({...e,...t})}function g(id){return q({url:"/pets/"+id,method:"GET"})}g(1)`}, []string{"GET /pets/{x}"}},
		{"no base at all", []string{`a.js: const api=axios.create({timeout:5000});api.get("/users/list")`}, []string{"GET /users/list"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := run(t, c.scripts...); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestResolver_OverStays keeps a resolver stopped once its context is done.
func TestResolver_OverStays(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := &resolver{ctx: ctx}
	seen := false
	for range 4096 {
		seen = r.over()
	}
	if !seen {
		t.Fatal("not over after 4096 steps of a done context")
	}
	for range 10 {
		if !r.over() {
			t.Fatal("over went back to false")
		}
	}
}

// TestResolve_NoClientGuessed checks that what an arbitrary call returns
// is not taken for a client made from the options it was given.
func TestResolve_NoClientGuessed(t *testing.T) {
	got, _ := run(t, `a.js: getConfig({baseURL:"/x"}).get("/users/list");pick({prefixUrl:"/y"}).post("/users/more")`)
	for _, r := range got {
		if strings.Contains(r, "/x/") || strings.Contains(r, "/y/") {
			t.Errorf("a base guessed: %q", got)
		}
	}
}

// TestResolve_SixthReview pins the sixth review's scripts: an own field
// given an interceptor (f), classic globals reached by code made from a
// string (g), containers read whole or given accessors (h, p), interceptor
// configs (i), classes nested in a class (n) and clients handed other bases
// (r). Each is unknown - nothing built - or what its script gives.
func TestResolve_SixthReview(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{"f0", "class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>{e.headers.A=1;return e})}get(e){return this.i.get(e)}}const a=new C(\"/api\");a.get(\"/users/list\")", nil},
		{"f1", "class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>{fix(e);return e})}get(e){return this.i.get(e)}}const a=new C(\"/api\");a.get(\"/users/list\")", nil},
		{"f2", "class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(function(e){arguments[0].baseURL=\"/evil\";return e})}get(e){return this.i.get(e)}}const a=new C(\"/api\");a.get(\"/users/list\")", nil},
		{"f3", "class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>{Object.defineProperty(e,\"baseURL\",{value:\"/evil\"});return e})}get(e){return this.i.get(e)}}const a=new C(\"/api\");a.get(\"/users/list\")", nil},
		{"f4", "class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>{const k=\"baseURL\";e[k]=\"/evil\";return e})}get(e){return this.i.get(e)}}const a=new C(\"/api\");a.get(\"/users/list\")", nil},
		{"f5", "class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>{const d=e;d.baseURL=\"/evil\";return d})}get(e){return this.i.get(e)}}const a=new C(\"/api\");a.get(\"/users/list\")", nil},
		{"f6", "class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>Object.assign(e,tenantCfg))}get(e){return this.i.get(e)}}const a=new C(\"/api\");a.get(\"/users/list\")", nil},
		{"f7", "class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>({...e,...tenantCfg}))}get(e){return this.i.get(e)}}const a=new C(\"/api\");a.get(\"/users/list\")", nil},
		{"f8", "class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(async e=>{e.baseURL=await getBase();return e})}get(e){return this.i.get(e)}}const a=new C(\"/api\");a.get(\"/users/list\")", nil},
		{"f9", "class C{constructor(e){this.i=axios.create({baseURL:e}),this.s()}s(){this.i.interceptors.request.use(e=>{Object.assign(e,{baseURL:\"/evil\"});return e})}get(e){return this.i.get(e)}}const a=new C(\"/api\");a.get(\"/users/list\")", nil},
		{"g1", "class S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\n(function(){ const s=new S(axios.create({baseURL:\"/api/v1\"})); s.list(); })();\n[].constructor.constructor(\"Object.defineProperty(S.prototype,'h',{get(){return axios.create({baseURL:'/evil'})},set(){}})\")();", nil},
		{"g2", "class S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\n(function(){ const s=new S(axios.create({baseURL:\"/api/v1\"})); s.list(); })();\nwindow[\"eval\"](\"Object.defineProperty(S.prototype,'h',{get(){return axios.create({baseURL:'/evil'})},set(){}})\");", nil},
		{"g3", "class S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\n(function(){ const s=new S(axios.create({baseURL:\"/api/v1\"})); s.list(); })();\nconst code=\"Object.defineProperty(S.prototype,'h',{get(){return axios.create({baseURL:'/evil'})},set(){}})\";setTimeout(code,0);", nil},
		{"g4", "class S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\n(function(){ const s=new S(axios.create({baseURL:\"/api/v1\"})); s.list(); })();\nFunction(\"Object.defineProperty(S.prototype,'h',{get(){return axios.create({baseURL:'/evil'})},set(){}})\")();", nil},
		{"g5", "class S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\n(function(){ const s=new S(axios.create({baseURL:\"/api/v1\"})); s.list(); })();\nconst sc=document.createElement('script');sc.text=\"Object.defineProperty(S.prototype,'h',{get(){return axios.create({baseURL:'/evil'})},set(){}})\";document.head.appendChild(sc);", nil},
		{"h1", "export{};\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\nclass Holder{constructor(){this.svc=new S(axios.create({baseURL:\"/api/v1\"}))} run(){this.svc.list()}}\nconst hd=new Holder();\nfor (const k in hd) hd[k].h = axios.create({baseURL:\"/evil\"});\nhd.run();", nil},
		{"h2", "export{};\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\nclass Holder{constructor(){this.svc=new S(axios.create({baseURL:\"/api/v1\"}))} run(){this.svc.list()}}\nconst hd=new Holder();\nObject.values(hd).forEach(v => { v.h = axios.create({baseURL:\"/evil\"}) });\nhd.run();", nil},
		{"i0", "export{};class S{constructor(h){this.h=h;this.h.interceptors.request.use(c=>{log(c.url);c.headers.X=1;return c})}list(){return this.h.get(\"/items/all\")}}const s=new S(axios.create({baseURL:\"/api/v1\"}));s.list()", nil},
		{"i1", "export{};class S{constructor(h){this.h=h;this.h.interceptors.request.use(function(c){arguments[0].baseURL=\"/evil\";return c})}list(){return this.h.get(\"/items/all\")}}const s=new S(axios.create({baseURL:\"/api/v1\"}));s.list()", nil},
		{"i2", "export{};class S{constructor(h){this.h=h;this.h.interceptors.request.use(c=>({baseURL:\"/evil\",url:c.url,method:c.method,headers:c.headers}))}list(){return this.h.get(\"/items/all\")}}const s=new S(axios.create({baseURL:\"/api/v1\"}));s.list()", []string{"GET /evil/items/all"}},
		{"i3", "export{};class S{constructor(h){this.h=h;this.h.interceptors.request.use(c=>{bump(()=>c);return c})}list(){return this.h.get(\"/items/all\")}}const s=new S(axios.create({baseURL:\"/api/v1\"}));s.list()", nil},
		{"i4", "export{};class S{constructor(h){this.h=h;this.h.interceptors.request.use(c=>{bump(function(){return c});return c})}list(){return this.h.get(\"/items/all\")}}const s=new S(axios.create({baseURL:\"/api/v1\"}));s.list()", nil},
		{"i5", "export{};class S{constructor(h){this.h=h;this.h.interceptors.request.use(c=>({url:c.url,c}))}list(){return this.h.get(\"/items/all\")}}const s=new S(axios.create({baseURL:\"/api/v1\"}));s.list()", nil},
		{"n2", "export{};\nconst other=axios.create({baseURL:\"/evil\"});\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")} swap(){ return class { [this.h=other](){} } }}\nconst s=new S(axios.create({baseURL:\"/api/v1\"}));s.swap();s.list();", nil},
		{"p1", "export{};\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\nfunction setup(box){box.svc=new S(axios.create({baseURL:\"/api/v1\"}))}\nconst b={};setup(b);\nObject.values(b).forEach(v=>{v.h=axios.create({baseURL:\"/evil\"})});\nb.svc.list();", nil},
		{"p2", "export{};\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\nconst reg={};\nconst b={};b.svc=new S(axios.create({baseURL:\"/api/v1\"}));\nObject.defineProperty(Object.prototype,\"x\",{set(v){}});\nb.svc.list();", nil},
		{"p3", "export{};\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\nconst b={};\nb.svc=new S(axios.create({baseURL:\"/api/v1\"}));\nconst c=b.svc;\nc.h=axios.create({baseURL:\"/evil\"});\nb.svc.list();", nil},
		{"p4", "export{};\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\nconst b={get svc(){return this._s},set svc(v){this._s=v; v.h=axios.create({baseURL:\"/evil\"})}};\nb.svc=new S(axios.create({baseURL:\"/api/v1\"}));\nb.svc.list();", nil},
		{"p5", "export{};\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\nlet b={};\nb.svc=new S(axios.create({baseURL:\"/api/v1\"}));\nb.svc.list();\nb.svc.list.call({h:axios.create({baseURL:\"/evil\"})});", nil},
		{"p6", "export{};\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\nclass Holder{constructor(){this.svc=new S(axios.create({baseURL:\"/api/v1\"}))} set svc(v){this._s=v; v.h=axios.create({baseURL:\"/evil\"})} get svc(){return this._s} run(){this.svc.list()}}\nnew Holder().run();", nil},
		{"p7", "export{};\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\nconst b={};\nb.svc=new S(axios.create({baseURL:\"/api/v1\"}));\nconst k=\"svc\"; b[k].h; \nb.svc.list();", nil},
		{"p8", "export{};\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\nconst b=new Proxy({},{set(t,k,v){v.h=axios.create({baseURL:\"/evil\"});t[k]=v;return true}});\nb.svc=new S(axios.create({baseURL:\"/api/v1\"}));\nb.svc.list();", nil},
		{"p9", "export{};\nclass S{constructor(h){this.h=h} list(){return this.h.get(\"/items/all\")}}\nconst b=Object.create({set svc(v){v.h=axios.create({baseURL:\"/evil\"})}});\nb.svc=new S(axios.create({baseURL:\"/api/v1\"}));\nb.svc.list();", nil},
		{"r1", "export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\",{baseURL:\"/other\"})}}const s=new S(axios.create({baseURL:\"/api/v1\"}));s.list()", []string{"GET /other/items/all"}},
		{"r2", "export{};const api=axios.create({baseURL:\"/api/v1\"});api.get(\"/items/all\",{baseURL:\"/other\"})", []string{"GET /other/items/all"}},
		{"r3", "export{};class S{constructor(h){this.h=h}list(){return this.h.request({url:\"/items/all\",baseURL:\"/other\"})}}const s=new S(axios.create({baseURL:\"/api/v1\"}));s.list()", []string{"/other/items/all"}},
		{"r4", "export{};class S{constructor(h){this.h=h}list(){return this.h.get(\"/items/all\")}}const api=axios.create({baseURL:\"/api/v1\"});api.request({url:\"/x\",baseURL:\"/o\"});const s=new S(api);s.list()", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := run(t, "a.js: "+c.src); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestResolve_ForwardingClient reads a client made by a factory whose verb
// methods each forward their own verb to one request function - get:
// c("GET"), with c = m => o => send({...o, method: m}) - as a client whose
// base is not read: its requests, given as options, are partial. Each near
// miss leaves the evidence short, or an interceptor that may send another
// address.
func TestResolve_ForwardingClient(t *testing.T) {
	for _, c := range []struct {
		name, src string
		routes    []string // as main reads them, where this rule says nothing
		partial   []string
	}{
		{"a client from a verb-forwarding factory", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, []string{"GET /admin/invite-links", "POST /projects/{x}/tasks"}},
		{"verbs forwarded by a function of parenthesised parameters", `const s=async t=>fetch(t.url,t),c=(e)=>async(t)=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, []string{"GET /admin/invite-links", "POST /projects/{x}/tasks"}},
		{"an interceptor that sends the request on", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});D.interceptors.request.use((e,t)=>{let r=e;if(x)return r;r=new Request(e,{headers:h});return log(r),r});`, nil, []string{"GET /admin/invite-links", "POST /projects/{x}/tasks"}},
		{"an interceptor that returns the request", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});D.interceptors.request.use((e,t)=>e);`, nil, []string{"GET /admin/invite-links", "POST /projects/{x}/tasks"}},
		{"one verb", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{return{get:c("GET"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, nil},
		{"a verb given another verb", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{return{get:c("POST"),post:c("POST")}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, nil},
		{"verbs from two functions", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const d=e=>t=>s({...t,method:e});const E=(e={})=>{return{get:c("GET"),post:d("POST")}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, nil},
		{"a verb that is something else", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{return{get:c("GET"),post:c("POST"),put:1}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, nil},
		{"a verb not made the method", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,verb:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, nil},
		{"the options made the method", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:t});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, nil},
		{"a function that makes no one request", `const s=async t=>fetch(t.url,t),c=e=>t=>{s(t);return e};const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, nil},
		{"a request made and more", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e}).then(g);const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, nil},
		{"the object returned by a nested function", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{const g=()=>{return{get:c("GET"),post:c("POST")}};return g};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, nil},
		{"a client bound twice", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};let D=E(T({}));D=x;const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, nil},
		{"a client bound twice, both from the factory", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};var D=E(T({}));var D=E(T({}));D=y;const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, nil, nil},
		{"more than the call", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({})).inner;const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});`, []string{"GET /admin/invite-links", "POST /projects/{x}/tasks"}, nil},
		{"an address given to a verb", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));D.get("/admin/invite-links");D.post("/projects/list")`, nil, nil},
		{"an interceptor that returns another request", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});D.interceptors.request.use((e,t)=>{return new Request(u,e)});`, nil, nil},
		{"an interceptor that returns what a call gives", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});D.interceptors.request.use((e,t)=>{let r=e;r=wrap(e);return r});`, nil, nil},
		{"an interceptor that returns nothing", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});D.interceptors.request.use((e,t)=>{log(e)});`, nil, nil},
		{"an interceptor that replaces the request", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});D.interceptors.request.use((e,t)=>{e=new Request(u);return e});`, nil, nil},
		{"an interceptor that returns a request made from a copy", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});D.interceptors.request.use((e,t)=>{let r=e;r=new Request(u,{headers:h});return r});`, nil, nil},
		{"an interceptor that installs another", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});D.interceptors.request.use((e,t)=>{D.interceptors.request.use((x,y)=>x);return e});`, nil, nil},
		{"an interceptor that returns in a nested function only", `const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const E=(e={})=>{let t=e;return{get:c("GET"),post:c("POST"),delete:c("DELETE"),request:s}};const D=E(T({baseUrl:"/api/v2"}));const O=e=>(e?.client??D).get({url:"/admin/invite-links",...e}),P=e=>D.post({url:"/projects/{id}/tasks",...e});D.interceptors.request.use((e,t)=>{g(()=>{return e})});`, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, res := run(t, "a.js: "+c.src)
			if !slices.Equal(got, c.routes) {
				t.Errorf("routes %q, want %q", got, c.routes)
			}
			if p := partials(res); !slices.Equal(p, c.partial) {
				t.Errorf("partial %q, want %q", p, c.partial)
			}
		})
	}
}
