"""Fake Moonraker for the openk2 tests. Answers /printer/objects/query with the print_stats.state
read from a file on every request (DOWN in the file: 503 for everything), /printer/objects/list
from the file "objects" and /printer/gcode/help from "help" (one name per line) next to it."""
import http.server, json, os, sys

state_file, port_file = sys.argv[1], sys.argv[2]
here = os.path.dirname(state_file)


def lines(name):
    with open(os.path.join(here, name)) as f:
        return [l.strip() for l in f if l.strip()]

class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        with open(state_file) as f:
            st = f.read().strip()
        if self.path.startswith("/printer/objects/query"):
            res = {"eventtime": 1.0, "status": {"print_stats": {"state": st}}}
        elif self.path == "/printer/objects/list":
            res = {"objects": lines("objects")}
        elif self.path == "/printer/gcode/help":
            res = {n: "help text" for n in lines("help")}
        else:
            res = None
        if st == "DOWN" or res is None:
            self.send_response(503)
            self.end_headers()
            return
        body = json.dumps({"result": res}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *a):
        pass

srv = http.server.HTTPServer(("127.0.0.1", 0), H)
with open(port_file, "w") as f:
    f.write(str(srv.server_address[1]))
srv.serve_forever()
