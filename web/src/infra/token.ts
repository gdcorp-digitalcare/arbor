// The browser's bearer tokens. The operator's own (localStorage `arbor.token`):
// read by the operator's door (api.ts) always, and by the client
// (infra/client.ts) when the operator is not acting as someone; written by the
// sign-in drawer (design/console/SignIn.tsx) and the invite page
// (design/console/Join.tsx); on the local profile a loopback caller needs none.
//
// The acting token, on a development node only (design/console/identity.ts:
// a participant's token the node minted, POST /v1/dev/tokens): held in this
// module's memory and nowhere else (never storage, the DOM, an address or a
// log), so a reload, a sign-out or "Back to operator" forgets it. While it is
// held the client speaks with it; the operator's door never does.
const TOKEN_KEY = 'arbor.token';
export const getToken = () => localStorage.getItem(TOKEN_KEY) ?? '';
export const setToken = (t: string) => (t ? localStorage.setItem(TOKEN_KEY, t) : localStorage.removeItem(TOKEN_KEY));

let acting = '';
/** The acting token, '' when the operator acts as themselves. */
export const getActingToken = () => acting;
export const setActingToken = (t: string) => { acting = t; };
/** The token a participant's call carries: the acting one while held, else the operator's. */
export const participantToken = () => acting || getToken();
