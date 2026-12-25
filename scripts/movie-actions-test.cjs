// Compatibility shim — canonical test moved to tests/e2e/movie-actions-test.cjs.
if (require.main === module) { require('../tests/e2e/movie-actions-test.cjs') } else { module.exports = require('../tests/e2e/movie-actions-test.cjs') }
