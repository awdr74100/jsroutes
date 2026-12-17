# Changelog

## v0.2.0

[compare changes](https://github.com/awdr74100/jsroutes/compare/v0.1.0...v0.2.0)

### 🚀 Enhancements

- **fetch:** Read import maps, and follow and link the modules they name ([#8](https://github.com/awdr74100/jsroutes/pull/8))
- **resolve:** Read API clients written as classes and objects, each instance with its own base ([#12](https://github.com/awdr74100/jsroutes/pull/12))
- **resolve:** Report a route behind a base read at run time as partial ([#18](https://github.com/awdr74100/jsroutes/pull/18))

### 🩹 Fixes

- **repo:** Give the release the notes git-cliff writes ([#1](https://github.com/awdr74100/jsroutes/pull/1))
- **repo:** Link each changelog entry to its pull request, as figwright does ([#4](https://github.com/awdr74100/jsroutes/pull/4))
- **resolve:** Read destructured settings, methods through spread options, and drop what no request sends ([#9](https://github.com/awdr74100/jsroutes/pull/9))
- **resolve:** Read a function's names once per call, so nested names stay linear ([#10](https://github.com/awdr74100/jsroutes/pull/10))
- **resolve:** Read what real Rails apps send - request.js verbs, defaulted options, name.json, pieces of a route ([#11](https://github.com/awdr74100/jsroutes/pull/11))
- **fetch:** Never let a request past the page's budget be sent ([#13](https://github.com/awdr74100/jsroutes/pull/13))
- **resolve:** No crash, no lost routes, no wrong bases from instance clients ([#15](https://github.com/awdr74100/jsroutes/pull/15))
- **resolve:** Leave a base unknown where a pattern, an accessor, a factory or a shadowed class hides it ([#17](https://github.com/awdr74100/jsroutes/pull/17))
- **resolve:** Leave out a url a wrapper puts a base in front of ([#19](https://github.com/awdr74100/jsroutes/pull/19))

### 📖 Documentation

- **bench:** The realworld benchmark prints 4 routes that are not in the API, not 5 ([#24](https://github.com/awdr74100/jsroutes/pull/24))

### ✅ Tests

- **fetch:** Hold the chunk-flood check to a hang under the race detector ([#5](https://github.com/awdr74100/jsroutes/pull/5))
- **bench:** Add RealWorld front ends in eight more frameworks ([#6](https://github.com/awdr74100/jsroutes/pull/6))
- **bench:** Eleven real front ends that call their API through a client of their own ([#7](https://github.com/awdr74100/jsroutes/pull/7))
- **bench:** A gate that runs main and a change over every real input ([#14](https://github.com/awdr74100/jsroutes/pull/14))
- **resolve:** Size the chain of defaults so a busy runner stays inside the linear bound ([#16](https://github.com/awdr74100/jsroutes/pull/16))

### ❤️ Contributors

- Roya ([@awdr74100](https://github.com/awdr74100))

## v0.1.0

### 🚀 Enhancements

- **resolve:** Find the API routes a web app's JavaScript calls ([daab1a3](https://github.com/awdr74100/jsroutes/commit/daab1a35493ac71bb2e4277dcd23f5e9409d3e5b))
- **fetch:** Fetch a page and the scripts it loads, safe against hostile sites ([eae1bc9](https://github.com/awdr74100/jsroutes/commit/eae1bc9f5d791080da3e01e923c3511836795eeb))
- **cli:** The `jsroutes` command ([3bacd3a](https://github.com/awdr74100/jsroutes/commit/3bacd3afe8159a56cb3a60b1ab70b55d8afa90c4))

### 📖 Documentation

- README, security policy, contributing guide and code of conduct ([d766d45](https://github.com/awdr74100/jsroutes/commit/d766d45660009ab4f76146749125cbdd0c6a9ccf))

### 🏡 Chore

- **repo:** Tooling: Taskfile, golangci-lint with godoclint, Renovate ([2cc6262](https://github.com/awdr74100/jsroutes/commit/2cc6262949d6fd0139af6c1bf7149161b72fdb96))

### ✅ Tests

- **bench:** RealWorld, HTTP client and real-app benchmarks ([a5f8083](https://github.com/awdr74100/jsroutes/commit/a5f80832988ed1e0c892210816f2cb0e60ecf0ce))
- Hold each check to what every system can show ([57275fc](https://github.com/awdr74100/jsroutes/commit/57275fceb08ad6a26fa4787c2b9abd93fe72d3f8))
- Write the 127.1 check as the linter reads it ([cbaef43](https://github.com/awdr74100/jsroutes/commit/cbaef4360dc82f29af26be1c89a98da4a797665d))

### 🤖 CI

- Test on three systems, lint workflows, release with signed provenance ([d30c66b](https://github.com/awdr74100/jsroutes/commit/d30c66bb72ccbf9fb9f7b24c9e7812203cf05c4a))
- Run the timing checks without the race detector ([3917c1e](https://github.com/awdr74100/jsroutes/commit/3917c1e5a79a65c16eda1ec9b92b1dbce4ea397e))

### ❤️ Contributors

- Roya ([@awdr74100](https://github.com/awdr74100))
