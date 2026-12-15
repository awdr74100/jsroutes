import { ofetch } from "ofetch";
import { API } from "./config.js";

const api = ofetch.create({ baseURL: API });

export const orders = () => api("/orders");
export const cancelOrder = (id) => api(`/orders/${id}`, { method: "DELETE" });
export const createCart = (body) => ofetch("/carts", { baseURL: API, method: "POST", body });
export const monthly = () => ofetch(`${API}/reports/monthly`);
