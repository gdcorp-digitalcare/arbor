import { connect } from '@arbor/client';

const arbor = connect({ url: 'http://127.0.0.1:8793' });

// Open a session at one of the roots the app exposes
// (the first, when none is named).
const session = await arbor.sessions.open('seed-team', {
  root: 'front',
});
await session.send('In one sentence: who wrote Middlemarch?');

// One stream carries everything the session sends out.
let live = '';
for await (const frame of session.follow()) {
  if (frame.type === 'delta') {
    // words as the model writes them: not saved
    live += frame.text;
  } else if (frame.type === 'message' && frame.kind === 'reply') {
    // the saved entry is the record
    console.log('streamed:', JSON.stringify(live.trim()));
    console.log('saved at position', frame.pos + ':',
      JSON.stringify(frame.payload.text.trim()));
    break;
  } else {
    console.log(frame.type, frame.kind ?? '');
  }
}
