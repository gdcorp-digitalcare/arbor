# A stand-in for seed 17's experiments service: answers GET /cohort with
# cohort "b" and counts the calls, writing the count to the file named as
# the first argument. Run: python3 stub.py /tmp/cohort-calls.txt
import http.server, json, sys
calls = 0
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        global calls
        calls += 1
        open(sys.argv[1], 'w').write(str(calls))
        body = json.dumps({"cohort": "b", "calls": calls}).encode()
        self.send_response(200); self.send_header('Content-Type', 'application/json'); self.send_header('Content-Length', str(len(body))); self.end_headers(); self.wfile.write(body)
    def log_message(self, *a): pass
http.server.HTTPServer(('127.0.0.1', 8795), H).serve_forever()
