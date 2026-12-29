// SPDX-License-Identifier: AGPL-3.0-only
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Net;
using System.Threading.Tasks;

namespace KamiyaDown.Desktop {
 public sealed class OwnedChild {
  Process child; StreamWriter log; Action<int> publishExit; readonly object gate = new object();
  public event Action<int> Exited;
  public int Id { get { var p=child;try{return p==null?0:p.Id;}catch(InvalidOperationException){return 0;} } }
  public bool Running { get { var p=child;try{return p!=null&&!p.HasExited;}catch(InvalidOperationException){return false;} } }
  public void Start(string executable, string arguments, string logPath, string launcher = null) {
   if (child != null) throw new InvalidOperationException("Child already owned");
   log = new StreamWriter(logPath, true) { AutoFlush = true };
   var p = new Process { StartInfo = new ProcessStartInfo(executable, arguments) { UseShellExecute = false, CreateNoWindow = true,
    RedirectStandardInput = true, RedirectStandardOutput = true, RedirectStandardError = true }, EnableRaisingEvents = true };
   if (launcher != null) p.StartInfo.EnvironmentVariables["KAMIYADOWN_DESKTOP_LAUNCHER"] = launcher;
   Action<string> output = text => { if (text != null) lock (gate) { try{if(log!=null)log.WriteLine(text);}catch(IOException){} } };
   p.OutputDataReceived += (s,e) => output(e.Data); p.ErrorDataReceived += (s,e) => output(e.Data);
   int published=0;
   Action<int> publish=code=>{if(System.Threading.Interlocked.Exchange(ref published,1)!=0)return;var callback=Exited;if(callback!=null)callback(code);};
   publishExit=publish;
   p.Exited += (s,e) => { int code;try{code=p.ExitCode;}catch{code=-1;}publish(code); };
   try { p.Start(); child = p; p.BeginOutputReadLine(); p.BeginErrorReadLine(); }
   catch { p.Dispose(); log.Dispose(); log = null; throw; }
  }
  public async Task Stop(int graceMilliseconds=10000) {
   var p = child; var publish=publishExit; child = null; publishExit=null;
   if (p == null) return;
   try {
    try { p.StandardInput.Close(); } catch (InvalidOperationException) { } catch(IOException) { }
    await Task.Run(() => { if (!p.WaitForExit(graceMilliseconds)) { p.Kill();if(!p.WaitForExit(2000))throw new TimeoutException("Owned child did not exit"); } if(publish!=null)publish(p.ExitCode); });
   } finally { p.Dispose(); lock (gate) { if (log != null) log.Dispose(); log = null; } }
  }
 }
 public static class BackendIdentity {
  public static Uri Address(IDictionary<string,object> meta, int ownedPid) {
   object value; int pid, port;
   if (!meta.TryGetValue("pid",out value) || !Int32.TryParse(Convert.ToString(value),out pid) || pid != ownedPid || pid <= 0 ||
       Policy.String(meta,"host") != "127.0.0.1" || !meta.TryGetValue("port",out value) || !Int32.TryParse(Convert.ToString(value),out port) || port < 1 || port > 65535) return null;
   return new Uri("http://127.0.0.1:" + port);
  }
  public static bool Health(IDictionary<string,object> meta, IDictionary<string,object> json) {
   object v; var data = json.ContainsKey("data") ? json["data"] as IDictionary<string,object> : null;
   return json.TryGetValue("success",out v) && v is bool && (bool)v && data != null &&
    Policy.String(data,"app") == "kamiyadown" && Policy.String(data,"version") == "v2.4.0" &&
    data.TryGetValue("protocolVersion",out v) && Convert.ToString(v) == "2" &&
    !System.String.IsNullOrEmpty(Policy.String(meta,"dataDirId")) && Policy.String(data,"dataDirId") == Policy.String(meta,"dataDirId");
  }
  public static Uri Probe(string dataDir, int pid) {
   try {
    string path = Path.Combine(dataDir,"backend.lock.json"); if (!File.Exists(path) || new FileInfo(path).Length > 65536) return null;
    var parser=new System.Web.Script.Serialization.JavaScriptSerializer{MaxJsonLength=65536};
    var meta = parser.Deserialize<Dictionary<string,object>>(File.ReadAllText(path)); Uri origin = Address(meta,pid); if (origin == null) return null;
    var request = (HttpWebRequest)WebRequest.Create(new Uri(origin,"/api/health")); request.Proxy = null; request.AllowAutoRedirect = false; request.Timeout = 1000;
    using (var response = (HttpWebResponse)request.GetResponse()) {
     if (response.StatusCode != HttpStatusCode.OK || response.ContentLength > 65536) return null;
     using (var input = response.GetResponseStream()) using (var reader = new StreamReader(input)) {
      var json = parser.Deserialize<Dictionary<string,object>>(reader.ReadToEnd()); return Health(meta,json) ? origin : null;
     }
    }
   } catch { return null; }
  }
 }
}
