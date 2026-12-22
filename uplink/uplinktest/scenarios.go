package uplinktest

// scenarios is the suite, in the order it runs: the document's §12, group
// by group.
var scenarios = []scenario{
	// the connection
	{name: "DialRefusedWithoutToken", section: "§2.1", about: "a dial with no token, or one that is not valid, is refused at the upgrade with 401", run: testDialWithoutToken},
	{name: "DialRefusedForAnotherApp", section: "§2.1, §2.2", about: "a hello naming another app is closed with 4403; a dial at another app's host with this app's token is refused with 403", run: testDialForAnotherApp},
	{name: "DialRefusedForUnknownVersion", section: "§2.1, §2.2", about: "a dial offering another subprotocol or none is refused with 426 (and uplink/1 at the reference edge); a hello whose v is not uplink/1 is closed with 4426", run: testDialUnknownVersion},
	{name: "HelloAnsweredWithWelcome", section: "§2.1, §2.3", about: "the upgrade is answered with uplink.1, hello with a welcome carrying every limit, a socket id and the app's origin", run: testHelloWelcome},
	{name: "HelloBoundsEnforced", section: "§2.2", about: "32 rules, 1,024 bytes of routes and a 64-byte node are welcomed; 33 rules, 1,025 bytes and a 65-byte node are closed with 4400", run: testHelloBounds},
	{name: "RepeatedHelloReplacesRoutes", section: "§2.2", about: "a repeated hello's routes replace the socket's from the next open on; a stream already open is not touched", run: testRepeatedHello},
	{name: "RepeatedHelloCannotChangeIdentity", section: "§2.2", about: "a repeated hello that changes its node or its fleet is closed with 4400", run: testRepeatedHelloIdentity},
	{name: "PingAnsweredWithoutWaking", section: "§2.4", about: "a ping, before welcome or after, is answered with the fixed pong; against the reference edge the app's object is not entered", run: testPing},
	{name: "PingSpellingIsExact", section: "§2.4, §5.2", about: `a ping spelled {"t": "ping"} is an unknown frame: 4002`, run: testPingSpelling},
	{name: "GoawayDrainsThenCloses", section: "§2.5", about: "after a node's goaway the edge opens no stream on its socket and the open one finishes; against the reference edge, its own goaway opens nothing new, then after the grace resets what is open with going_away and closes with 1000", run: testGoawayDrains},
	{name: "NewSocketPreferredAfterGoaway", section: "§2.5, §2.7", about: "the most recently accepted socket takes requests, and a socket that sent goaway (or, at the reference edge, was sent one) takes none", run: testNewSocketPreferred},
	{name: "GoawayDeployHandled", section: "§2.5", reference: whyDeploy, about: "the reference edge sends goaway deploy; the node's new socket takes the requests and the old one closes with 1000 after the grace", run: testGoawayDeploy},
	{name: "Close1001Handled", section: "§5.1", reference: why1001, about: "the reference edge closes with 1001; the node's new socket takes the requests", run: testClose1001},
	// streams
	{name: "RequestRoundTrip", section: "§3.1", about: "the method, the path with its percent-encoding, the raw query and the headers reach the node as a set (lower-case names, repeated values joined, hop-by-hop and cf-*/cdn-loop dropped, x-forwarded-for, x-forwarded-proto and x-request-id the edge's, accept-encoding identity), and the response the caller", run: testRoundTrip},
	{name: "PathNotRewritten", section: "§1.1, §3.1", about: "no prefix added or stripped, percent-encoding unchanged, the query as received", run: testPathNotRewritten},
	{name: "BodyUntransformed", section: "§1.1", about: "a request and a response body of every byte value, compressible and not, arrive byte for byte", run: testBodyUntransformed},
	{name: "SetCookieKeptApart", section: "§3.1", about: "two set-cookie in head reach the caller as two headers", run: testSetCookie},
	{name: "AuthorizationUntouched", section: "§3.1, §11", about: "the caller's authorization reaches the node as sent", run: testAuthorization},
	{name: "BodyChunkedWithinFrame", section: "§3.1, §8", about: "a body larger than a frame is split into data frames of at most limits.frame, header included; frames of exactly the limit are accepted", run: testChunkedWithinFrame},
	{name: "StreamsInterleave", section: "§3", about: "of two streams, one stalled, the other completes", run: testInterleave},
	{name: "ResponseBeforeRequestEnds", section: "§3.2", about: "a head the node sends before it has read the request is accepted, the request still carried, and the answer reaches the caller; against the reference edge the request is still open when head arrives, and a cancel of the request half releases the held answer at once", run: testEarlyAnswer},
	{name: "CancelFromCaller", section: "§3.3", about: "a caller that goes away, before head or after, makes the edge reset the stream with cancel", run: testCancelFromCaller},
	{name: "CancelFromNode", section: "§3.3, §3.4", about: "a reset after a head that carried content-length reaches the caller as a reset, never a clean end; without one nothing is asserted", run: testCancelFromNode},
	{name: "IdleStreamReset", section: "§2.3, §3.3", about: "a stream with no frame for idle_ms is reset with idle, and its GET answered 503 with no other socket", run: testIdle},
	{name: "StreamsBoundEnforced", section: "§2.3", about: "the edge opens no stream past limits.streams on a socket; a request past it is answered 503", run: testStreamsBound},
	// exposure
	{name: "PathOutsideRulesIs404", section: "§6.2, §6.4", about: "a path outside the rules is 404 not_found.route in the node's envelope, its traceId the request's", run: testOutsideRules},
	{name: "PrefixRuleAdmitsBarePath", section: "§6.2", about: "a prefix rule admits the path without its last / and every path under it, not a longer name", run: testPrefixBare},
	{name: "MethodListEnforced", section: "§6.2", about: "a method a rule does not list is outside it: 404", run: testMethodList},
	{name: "TrickPathsRefused", section: "§6.2", about: "%2F and %2f in a segment and an empty segment are 400; a dot segment is 400 or judged by the rules as resolved, and never reaches the node with its dots", run: testTrickPaths},
	{name: "NodeRefusesWhatItDoesNotExpose", section: "§5.3, §6.2", about: "a stream the node resets not_exposed before head is answered 404 not_found.route", run: testNodeRefuses},
	{name: "AnotherAppsPathIs404", section: "§6.2", about: "a session path naming another app is outside the rules and never reaches the node", run: testAnotherApp},
	{name: "CallbackForwardedUndeclared", section: "§10.1", about: "the tenant's callback reaches the node's callback route undeclared, query unchanged, only a redirect relayed; the same path at the app's host is 404", run: testCallback},
	// limits
	{name: "RequestBodyPastLimitIs413", section: "§2.3", about: "a Content-Length past request_body is 413 req.invalid.too_large, and no stream is opened", run: testBodyPast413},
	{name: "ChunkedBodyPastLimitReset", section: "§2.3", about: "a chunked body past request_body: the reference edge opens, sends at most request_body and resets with too_large; an edge by URL answers the caller 413 req.invalid.too_large and either opens no stream for it (an edge that has the whole body first, which the name, kept for the records that cite it, does not say) or opens, sends at most request_body and resets with too_large", run: testChunkedPast},
	{name: "SlowCallerOverflows", section: "§8", about: "a caller that reads nothing gets its stream reset with overflow; the other streams continue", run: testSlowCaller},
	{name: "LongStreamUnbounded", section: "§8", about: "a follower that keeps up reads more than response_body in total", run: testLongStream},
	// the faults
	{name: "DroppedSocketMidStream", section: "§3.3, §3.4, §12", about: "a socket cut with a GET and a POST before head and a stream after: the GET retried once on the other socket, the POST 502 unavailable.uplink retryable, the third aborted", run: testDropped},
	{name: "NoSocketIs503", section: "§3.3, §12", about: "the app's only socket dropped: 503 with retry-after; after a new dial the next request succeeds", run: testNoSocket},
	{name: "OversizedFrame", section: "§5.1, §12", about: "a message past limits.frame closes the socket with 4413", run: testOversized},
	{name: "UnknownFrame", section: "§5.2, §12", about: `t "window", a binary frame of kind 0x02, a known frame with a field added and a reset code "later" each close with 4002, the streams lost`, run: testUnknownFrame},
	{name: "ResetRace", section: "§4.2, §12", about: "both sides reset a stream at once and late frames for it follow: nothing happens, the socket stays up, the next stream has a new id", run: testResetRace},
	{name: "StaleStreamIdAfterHibernation", section: "§4.2, §12", reference: whyEvict, about: "an object evicted and woken by a late data discards it, and its next open does not reuse an id", run: testStaleID},
	{name: "TwoFleets", section: "§2.8, §12", about: "a node of another fleet is closed with 4409 while the app's fleet is connected, and connects once it has gone", run: testTwoFleets},
	{name: "RedeployDropsEverySocket", section: "§2.7, §12", reference: whyRestart, about: "a redeploy drops every socket with no close frame and routes nothing to a socket from before", run: testRedeploy},
}
