from pathlib import Path
from http.server import ThreadingHTTPServer, SimpleHTTPRequestHandler
from html.parser import HTMLParser
import unittest, threading, urllib.request, urllib.error, subprocess, re, json, shutil
ROOT=Path(__file__).resolve().parent
class Handler(SimpleHTTPRequestHandler):
 def __init__(self,*args,**kw):super().__init__(*args,directory=str(ROOT/'fixtures'),**kw)
 def log_message(self,*args):pass
 def do_GET(self):
  if self.path=='/attachment.ass':
   self.send_response(200);self.send_header('Content-Disposition','attachment; filename="fixture.ass"');self.send_header('Content-Type','text/plain');self.end_headers();self.wfile.write((ROOT/'fixtures/fixture.ass').read_bytes());return
  if self.path=='/failure':self.send_error(500,'synthetic failure');return
  if self.path=='/redirect':self.send_response(302);self.send_header('Location','http://127.0.0.1:1/not-owned');self.end_headers();return
  super().do_GET()
class NoRedirect(urllib.request.HTTPRedirectHandler):
 def redirect_request(self,*args,**kw):return None
class Tests(unittest.TestCase):
 @classmethod
 def setUpClass(c):
  c.server=ThreadingHTTPServer(('127.0.0.1',0),Handler);c.thread=threading.Thread(target=c.server.serve_forever,daemon=True);c.thread.start();c.base='http://127.0.0.1:'+str(c.server.server_port);c.client=urllib.request.build_opener(urllib.request.ProxyHandler({}),NoRedirect())
 @classmethod
 def tearDownClass(c):c.server.shutdown();c.server.server_close();c.thread.join()
 def get(self,path):return self.client.open(self.base+path,timeout=3)
 def test_local_blank_target_and_form_inputs(self):
  with self.get('/index.html') as q:body=q.read().decode()
  self.assertIn('target="_blank"',body);self.assertIn('type="file" multiple',body);self.assertIn("window.open('about:blank')",body);self.assertIn('window.close()',body);self.assertIn('createObjectURL',body)
 def test_fixture_JS_parses_without_DOM_or_execution(self):
  body=(ROOT/'fixtures/index.html').read_text(encoding='utf-8');script=re.search(r'<script>(.*?)</script>',body,re.S).group(1)
  p=subprocess.run([shutil.which('node'),'-e','new Function('+json.dumps(script)+');'],capture_output=True);self.assertEqual(p.returncode,0,p.stderr.decode())
 def test_ASS_and_attachment_events(self):
  for path in ['/fixture.ass','/attachment.ass']:
   with self.get(path) as q:
    body=q.read().decode();self.assertEqual(sum(x.startswith('Dialogue:') for x in body.splitlines()),1)
    if path=='/attachment.ass':self.assertTrue(q.headers['Content-Disposition'].startswith('attachment'))
 def test_server_errors_are_not_successful_files(self):
  for path,code in [('/failure',500),('/missing',404)]:
   with self.assertRaises(urllib.error.HTTPError) as caught:self.get(path)
   self.assertEqual(caught.exception.code,code)
 def test_redirect_is_observed_not_followed(self):
  with self.assertRaises(urllib.error.HTTPError) as caught:self.get('/redirect')
  self.assertEqual(caught.exception.code,302);self.assertEqual(caught.exception.headers['Location'],'http://127.0.0.1:1/not-owned')
if __name__=='__main__':unittest.main(verbosity=2)
