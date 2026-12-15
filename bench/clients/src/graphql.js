import { GraphQLClient, gql } from "graphql-request";
import { API } from "./config.js";

const client = new GraphQLClient(`${API}/graphql`);

export const viewer = () => client.request(gql`query { viewer { id } }`);
