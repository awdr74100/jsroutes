import axios from "axios";
import { API } from "./config.js";

const api = axios.create({ baseURL: API });

export const listUsers = () => api.get("/users");
export const addRole = (id, role) => api.post(`/users/${id}/roles`, { role });
export const health = () => axios({ url: `${API}/health`, method: "put" });
export const endSession = (id) => axios.request({ url: API + "/sessions/" + id, method: "DELETE" });
