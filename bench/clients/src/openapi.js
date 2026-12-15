import createClient from "openapi-fetch";
import { ORIGIN } from "./config.js";

const client = createClient({ baseUrl: ORIGIN + "/v1" });

export const post = (id) => client.GET("/blogposts/{post_id}", { params: { path: { post_id: id } } });
export const publish = (body) => client.POST("/blogposts", { body });
export const unpublish = (id) => client.DELETE("/blogposts/{post_id}", { params: { path: { post_id: id } } });
