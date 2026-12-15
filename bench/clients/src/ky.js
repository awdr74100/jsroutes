import ky from "ky";
import { API } from "./config.js";

const api = ky.create({ prefix: API });

export const listItems = () => api.get("items").json();
export const updateItem = (id, body) => api.patch(`items/${id}`, { json: body }).json();
export const login = (body) => ky.post(API + "/login", { json: body });
export const ping = () => ky(`${API}/ping`, { method: "head" });
