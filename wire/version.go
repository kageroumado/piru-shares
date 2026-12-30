package wire

// ProtocolVersion is the version of the interface in docs/protocol: the link, the wire format,
// the endpoints, their headers and answers, and the proof of work. GET /api/s/health reports it
// as "version". It moves only when a client built for the current version would fail against the
// next one. An addition that existing clients ignore, such as a new header in an answer, keeps
// it.
const ProtocolVersion = 1
