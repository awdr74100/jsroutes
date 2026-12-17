package jsroutes_test

import (
	"context"
	"fmt"

	"github.com/awdr74100/jsroutes"
)

// ExampleResolve follows a base defined in one module, through a client
// created in another, to the route a request is sent to.
func ExampleResolve() {
	configJS := `export const API = "/api/v2";`
	usersJS := "import { API } from \"./config.js\";\n" +
		"const http = axios.create({ baseURL: API });\n" +
		"http.delete(`/users/${id}`);"

	res := jsroutes.Resolve(context.Background(), []jsroutes.Script{
		{URL: "https://app.example.com/config.js", Source: configJS},
		{URL: "https://app.example.com/users.js", Source: usersJS},
	}, nil)
	for _, r := range res.Routes {
		fmt.Println(r.Method, r.Path)
	}
	fmt.Println(res.Fragments)
	// Output:
	// DELETE /api/v2/users/{x}
	// [/api/v2 /users/{x}]
}

// ExampleResolve_partial reports a route whose base is read only at run
// time as what follows the base, apart from the routes whose base is known.
func ExampleResolve_partial() {
	appJS := `const api = axios.create({ baseURL: window.API_URL });
api.post("/tasks", { title });`

	res := jsroutes.Resolve(context.Background(), []jsroutes.Script{
		{URL: "https://app.example.com/app.js", Source: appJS},
	}, nil)
	fmt.Println(len(res.Routes))
	for _, r := range res.Partial {
		fmt.Println(r.Method, "{base}"+r.Path, r.Body)
	}
	// Output:
	// 0
	// POST {base}/tasks [title]
}
