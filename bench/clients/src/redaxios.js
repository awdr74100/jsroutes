import redaxios from "redaxios";
import { API } from "./config.js";

const api = redaxios.create({ baseURL: API });

export const invoices = () => api.get("/invoices");
export const pay = (id) => api.post(`/invoices/${id}/pay`);
