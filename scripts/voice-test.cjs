// Compatibility shim — canonical test moved to tests/e2e/voice-test.cjs.
if (require.main === module) { require('../tests/e2e/voice-test.cjs') } else { module.exports = require('../tests/e2e/voice-test.cjs') }
