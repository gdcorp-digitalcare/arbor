package script

import (
	"encoding/json"
	"strings"
)

// plainProgram is the bundle a manifest-only publish runs: the same
// activation protocol the SDK's runtime.ts speaks (vm.go), with no hooks and
// no tools. Its receive is the loop and the reply it produces; a batch's
// boot (without a task) and terminate do nothing but go on the record. The manifest is compiled in so the activation can
// answer with each agent's instructions and defaults.
func plainProgram(manifest json.RawMessage) string {
	var b strings.Builder
	b.WriteString("var " + GlobalName + " = (function () {\n  var MANIFEST = ")
	b.Write(manifest)
	b.WriteString(`;
  return {
    manifest: function () { return MANIFEST; },
    activate: function (name, host) {
      var def = (MANIFEST.agents || {})[name] || {};
      var effect = function (kind, payload) { return JSON.parse(host.effect(kind, JSON.stringify(payload))); };
      return {
        instructions: typeof def.instructions === 'string' ? def.instructions : '',
        defaults: def.defaults || {},
        hooks: [],
        receive: function (messagesJSON) {
          var all = JSON.parse(messagesJSON);
          var isBoot = function (m) { return m.kind === 'boot'; };
          var tasked = all.some(function (m) { return isBoot(m) && m.payload && typeof m.payload.task === 'string' && m.payload.task.trim() !== ''; });
          var unseen = function (keep) {
            var at = [];
            all.forEach(function (m, i) { if (!m.resumed && keep(m)) at.push(i); });
            return at;
          };
          var finish = function (ran) {
            var at = unseen(function (m) { return !ran || (isBoot(m) && !tasked); });
            if (at.length > 0) effect('journalFirst', { at: at });
            return '{}';
          };
          var terminating = all.some(function (m) { return m.kind === 'terminate'; });
          if (terminating || !(tasked || all.length === 0 || all.some(function (m) { return !isBoot(m); }))) {
            return Promise.resolve(finish(false));
          }
          var work = all.filter(function (m) { return !m.resumed && (tasked || !isBoot(m)); });
          return host.call('loop', JSON.stringify({ messages: work })).then(function (raw) {
            var r = JSON.parse(raw);
            if (r.reply) effect('emit', { kind: 'reply', payload: { text: r.reply } });
            return finish(!!r.ran);
          });
        },
        tools: function () { return '[]'; },
        callTool: function (name) { return Promise.reject(new Error('no tool named ' + JSON.stringify(name))); }
      };
    }
  };
})();
`)
	return b.String()
}
