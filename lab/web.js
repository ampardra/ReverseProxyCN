// Test fixtures only. The Go proxy has its own HTTP parser and encoder.
const http = require("node:http");
const front = process.env.FRONT;

function reply(res, status, type, body) {
  res.writeHead(status, {
    "Content-Type": type,
    "Content-Length": Buffer.byteLength(body),
  });
  res.end(body);
}

async function serve(req, res) {
  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  const body = Buffer.concat(chunks);

  if (!front) {
    if (req.method === "POST") {
      return reply(res, 201, "application/octet-stream", body);
    }
    return reply(res, 200, "text/plain", "shared-backend");
  }

  res.setHeader("X-Frontend", front);
  if (req.url.split("?")[0] === "/headers") {
    const seen = ["connection", "x-test", "x-keep", "host", "x-forwarded-for"]
      .map(key => key + "=" + (req.headers[key] ?? "absent")).join("\n");
    res.setHeader("Connection", "X-Test");
    res.setHeader("X-Test", "response");
    res.setHeader("X-Keep", "response");
    console.log(front, req.headers["x-request-id"], "sending Connection: X-Test, X-Test: response");
    return reply(res, 200, "text/plain", seen + "\n");
  }

  const post = req.method === "POST";
  const result = await fetch("http://backend:3000/", {
    method: req.method, body: post ? body : undefined, signal: AbortSignal.timeout(3000)
  });
  const data = Buffer.from(await result.arrayBuffer());
  res.setHeader("X-Backend", "backend");
  if (post) {
    res.setHeader("X-Received-Bytes", body.length);
    return reply(res, result.status, "application/octet-stream", data);
  }
  reply(res, 200, "text/html", "<h1>" + front + "</h1><p>" + data + "</p>\n");
}

http.createServer((req, res) => serve(req, res).catch(err => {
  console.error(err.message);
  res.destroy();
})).listen(3000, "0.0.0.0");
