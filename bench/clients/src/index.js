import * as axios from "./axios.js";
import * as redaxios from "./redaxios.js";
import * as ky from "./ky.js";
import * as ofetch from "./ofetch.js";
import * as wretch from "./wretch.js";
import * as openapi from "./openapi.js";
import * as superagent from "./superagent.js";
import * as jquery from "./jquery.js";
import * as native from "./native.js";
import * as wrapper from "./wrapper.js";
import * as graphql from "./graphql.js";

// kept from tree shaking, as an app keeps what its pages call
window.api = { axios, redaxios, ky, ofetch, wretch, openapi, superagent, jquery, native, wrapper, graphql };
document.addEventListener("click", () => import("./lazy.js").then((m) => m.audit(1)));
