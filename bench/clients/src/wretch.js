import wretch from "wretch";
import { API } from "./config.js";

const api = wretch(API);

export const posts = () => api.get("/posts").json();
export const removePost = (id) => api.url(`/posts/${id}`).delete().res();
export const comment = (id, c) => api.url(`/posts/${id}/comments`).post(c).json();
