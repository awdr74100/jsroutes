package jsroutes

import (
	"slices"
	"testing"
)

// TestResolve_APIs reads requests that client libraries describe in shapes
// of their own, as minified builds write them.
func TestResolve_APIs(t *testing.T) {
	cases := []struct {
		name    string
		scripts []string
		want    []string
	}{
		// API definitions with endpoints
		{
			"endpoints joined to their base query",
			[]string{"a.js: ka=Da({reducerPath:`api`,baseQuery:Zn({baseUrl:`/api/rtk`}),endpoints:e=>({getUser:e.query({query:e=>`users/${e}`}),listPosts:e.query({query:()=>`posts`}),addUser:e.mutation({query:e=>({url:`users`,method:`POST`,body:e})}),deleteUser:e.mutation({query:e=>({url:`users/${e}`,method:`DELETE`})})})})"},
			[]string{"DELETE /api/rtk/users/{x}", "GET /api/rtk/posts", "GET /api/rtk/users/{x}", "POST /api/rtk/users"},
		},
		{
			"endpoints injected into a definition",
			[]string{"a.js: ka=Da({baseQuery:Zn({baseUrl:`/api/rtk`}),endpoints:e=>({})});Pa=ka.injectEndpoints({endpoints:e=>({getInvoice:e.query({query:e=>({url:`invoices/${e}`})}),payInvoice:e.mutation({query:({id:e,...t})=>({url:`invoices/${e}/pay`,method:`PATCH`,body:t})})})})"},
			[]string{"GET /api/rtk/invoices/{x}", "PATCH /api/rtk/invoices/{x}/pay"},
		},
		{
			"a query function with a block body",
			[]string{"a.js: x=D({baseQuery:Z({baseUrl:`/api`}),endpoints:b=>({one:b.query({query(id){return{url:`items/${id}`}}}),two:b.query({query:id=>{const q=1;return`things/${id}`}})})})"},
			[]string{"GET /api/things/{x}"},
		},
		{"injected endpoints of a definition not read", []string{"a.js: Pa=ka.injectEndpoints({endpoints:e=>({g:e.query({query:e=>`invoices/${e}`})})})"}, nil},
		{"endpoints with no base query", []string{"a.js: x=D({endpoints:e=>({g:e.query({query:e=>`users/${e}`})})})"}, nil},
		// procedure clients
		{
			"procedures of a client given its address",
			[]string{"a.js: Nm=km({links:[Sm({url:`/api/trpc`})]}),Pm=e=>Nm.user.byId.query(e),Fm=e=>Nm.user.create.mutate(e)"},
			[]string{"GET /api/trpc/user.byId", "POST /api/trpc/user.create"},
		},
		{
			"links split by condition",
			[]string{"a.js: Im=`/api/trpc2`,Lm=km({links:[Op({condition:e=>e.type===`subscription`,true:ym({url:Im}),false:Sm({url:Im})})]}),Rm=()=>Lm.post.list.query()"},
			[]string{"GET /api/trpc2/post.list"},
		},
		{"a member chain of no procedure client", []string{"a.js: Nm=km({other:1}),Pm=e=>Nm.user.byId.query(e)"}, nil},
		{"a chain too short to name a procedure", []string{"a.js: Nm=km({links:[Sm({url:`/api/trpc`})]}),Pm=e=>Nm.query(e)"}, nil},
		// GraphQL clients
		{
			"a GraphQL endpoint given to a client",
			[]string{"a.js: k3=new U4({link:new l3({uri:`/api/apollo/graphql`}),cache:new l4});new G(`https://x.test/graphql`)"},
			[]string{"POST /api/apollo/graphql", "POST https://x.test/graphql"},
		},
		{"an address that is no GraphQL endpoint", []string{"a.js: new U4({uri:`/api/things`});new L(`/api/graph`)"}, nil},
		// a request's method as its first argument
		{"a verb, then the address", []string{"a.js: const B=`/api`;this.http.request(`PATCH`,B+`/users/`+id,{body:b})"}, []string{"PATCH /api/users/{x}"}},
		{"a first argument that is no verb", []string{"a.js: const B=`/api`;cache.request(`thing`,B+`/users/`+id)"}, []string{"/api/users/{x}"}},
		// fetch taken from a parameter
		{"fetch destructured from a parameter", []string{"a.js: async function l({fetch:e,params:t}){return(await e(`/api/sk/items/${t.id}`)).json()}"}, []string{"GET /api/sk/items/{x}"}},
		{"another member destructured", []string{"a.js: async function l({load:e,params:t}){return e(`/api/sk/items/${t.id}`)}"}, nil},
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
