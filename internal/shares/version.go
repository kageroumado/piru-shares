package shares

// Release is this program's version, MAJOR.MINOR.PATCH, tagged vMAJOR.MINOR.PATCH in git and
// reported in GET /api/s/health as "release" and by piru-shares -version. Every release that
// changes what the server does moves it: PATCH for a fix, MINOR for something new that existing
// clients keep working with, MAJOR when the protocol version (wire.ProtocolVersion) moves.
const Release = "1.1.1"
