module.exports = {
  mode: "production",
  entry: "./src/index.js",
  output: { path: __dirname + "/dist/webpack", publicPath: "/", filename: "main.[contenthash:8].js", chunkFilename: "[id].[contenthash:8].chunk.js", clean: true },
};
