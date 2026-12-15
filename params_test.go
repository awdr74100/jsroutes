package jsroutes

import (
	"slices"
	"strings"
	"testing"
)

// TestResolve_Params reads parameters in each client form, not look-alikes.
func TestResolve_Params(t *testing.T) {
	for _, c := range []struct {
		name, src   string
		query, body []string
	}{
		{"an address's query", `const B="/api";fetch(B+"/items?sort=asc&limit="+n)`, []string{"limit", "sort"}, nil},
		{"a client's data and its params", `const B="/api";axios.post(B+"/users",{name:n,email:e},{params:{notify:1}})`, []string{"notify"}, []string{"email", "name"}},
		{"params in a get's options", `const B="/api";axios.get(B+"/search",{params:{q,page:2},headers:{a:1}})`, []string{"page", "q"}, nil},
		{"a body JSON.stringify writes", `const B="/api";fetch(B+"/login",{method:"POST",body:JSON.stringify({username:u,password:p})})`, nil, []string{"password", "username"}},
		{"a config object's data", `const B="/api";$.ajax({url:B+"/prefs",type:"PUT",data:{theme:t,lang:l}})`, nil, []string{"lang", "theme"}},
		{"data a GET sends goes in its query", `const B="/api";$.ajax({url:B+"/find",type:"GET",data:{term:t}})`, []string{"term"}, nil},
		{"a post given options, not data", `const B="/api";ky.post(B+"/notes",{json:{title:t,tags}})`, nil, []string{"tags", "title"}},
		{"options with a body and a query", `const B="/api";ofetch(B+"/carts",{method:"POST",body:{sku,qty},query:{coupon:c}})`, []string{"coupon"}, []string{"qty", "sku"}},
		{"data a get is given, as jQuery takes it", `const B="/api";$.get(B+"/legacy",{id:1,view:"x"})`, []string{"id", "view"}, nil},
		{"URLSearchParams", `const B="/api";fetch(B+"/form",{method:"POST",body:new URLSearchParams({a:1,b:2})})`, nil, []string{"a", "b"}},
		{"openapi-fetch's query and path", `const B="/api";client.GET(B+"/pets/{id}",{params:{path:{id},query:{limit:10}}})`, []string{"limit"}, nil},
		{"jQuery's data without a type is a GET's", `const B="/api";$.ajax({url:B+"/find",data:{term:t}})`, []string{"term"}, nil},
		{"jQuery's data with a method", `const B="/api";$.ajax({url:B+"/find",method:"POST",data:{term:t}})`, nil, []string{"term"}},
		// look-alikes
		{"fetch's options are never data", `const B="/api";fetch(B+"/x/y",{redirect:"follow",keepalive:!0,referrerPolicy:"no-referrer"})`, nil, nil},
		{"fetch's options a framework adds", `const B="/api";fetch(B+"/x/y",{next:{revalidate:60},priority:"high"})`, nil, nil},
		{"axios's options", `const B="/api";axios.get(B+"/x/y",{validateStatus:s,maxRedirects:0,onDownloadProgress:p})`, nil, nil},
		{"fetch's init of any key", `const B="/api";fetch(B+"/x/y",{cf:{cacheTtl:5}})`, nil, nil},
		{"a fetch option another client takes", `const B="/api";ky.get(B+"/x/y",{keepalive:!0})`, nil, nil},
		{"a framework's fetch option another client takes", `const B="/api";ky.get(B+"/x/y",{priority:"high"})`, nil, nil},
		{"one axios option", `const B="/api";axios.get(B+"/x/y",{validateStatus:s})`, nil, nil},
		{"ky's options", `const B="/api";ky.get(B+"/x/y",{retry:2,hooks:h,throwHttpErrors:!1})`, nil, nil},
		{"data in a name, not written out", `const B="/api";axios.put(B+"/users/"+id,payload)`, nil, nil},
		{"a body spread from elsewhere shows only what it writes", `const B="/api";fetch(B+"/x/y",{method:"POST",body:JSON.stringify({...rest,id})})`, nil, []string{"id"}},
		{"a key that is no name", `const B="/api";fetch(B+"/x/y",{method:"POST",body:JSON.stringify({"a b":1,[k]:2})})`, nil, nil},
		{"a query that names nothing", `const B="/api";fetch(B+"/x/y?=1&&")`, nil, nil},
		{"an object that is not sent", `const B="/api";const r=B+"/x/y";log(r,{name:1})`, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := Resolve(t.Context(), []Script{{URL: site + "a.js", Source: c.src}}, nil)
			var query, body []string
			for _, r := range res.Routes {
				query, body = append(query, r.Query...), append(body, r.Body...)
			}
			if !slices.Equal(query, c.query) || !slices.Equal(body, c.body) {
				t.Errorf("query %q body %q, want %q %q (routes %+v)", query, body, c.query, c.body, res.Routes)
			}
		})
	}
}

// TestQueryNames reads query parameter names and skips non-names.
func TestQueryNames(t *testing.T) {
	for in, want := range map[string]string{
		"/a?b=1&c=":        "b c",
		"/a?b[]=1&c.d=2#e": "b[] c.d",
		"/a":               "",
		"/a?=1&&%zz=2":     "",
	} {
		if got := strings.Join(queryNames(in), " "); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
