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
