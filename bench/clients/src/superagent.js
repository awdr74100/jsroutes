import request from "superagent";
import { API } from "./config.js";

export const tags = () => request.get(`${API}/tags`);
export const saveTag = (t) => request.post(API + "/tags").send(t);
export const deleteTag = (id) => request.delete(`${API}/tags/${id}`);
