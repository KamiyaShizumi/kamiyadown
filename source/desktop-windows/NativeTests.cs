// SPDX-License-Identifier: AGPL-3.0-only
using System;
using System.Collections;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Reflection;

namespace KamiyaDown.Desktop {
 public static class NativeTests {
  public static int Run(string report,bool shortcutsOnly=false){
   if(String.IsNullOrEmpty(report)||File.Exists(report))throw new ArgumentException("Pass a new --report path");
   if(shortcutsOnly)return ShortcutChecks(report);
   report=Path.GetFullPath(report);int count=0;
   Action<bool,string> check=(pass,name)=>{if(!pass)throw new Exception("FAIL: "+name);count++;};
   using(var stream=Assembly.GetExecutingAssembly().GetManifestResourceStream("KamiyaDown.RouteCases"))using(var reader=new StreamReader(stream)){
    var cases=Policy.Json.Deserialize<List<Dictionary<string,object>>>(reader.ReadToEnd());var origin=new Uri("http://127.0.0.1:53123");
    foreach(var c in cases){
     string result=Policy.Route((string)c["url"],origin,(bool)c["main"],(bool)c["popup"],(bool)c["top"],(bool)c["user"],(bool)c["download"]);
     check(result==(string)c["expected"],(string)c["url"]+" => "+result);
    }
    check(!Policy.Own("http://user@127.0.0.1:53123/",origin),"userinfo rejected");
    check(!Policy.Own("http://127.0.0.1:53124/",origin),"other port rejected");
   }
   var state=new NavigationState();check(!state.Ready&&!state.Busy,"initial disabled");state.Ready=true;state.Busy=true;state.Provisional();
   check(state.Ready&&!state.Busy,"cancelled attachment preserves ready");state.Committed();check(!state.Ready&&!state.Busy,"committed document resets ready");
   state.Ready=true;state.Provisional();check(state.Ready,"failed provisional navigation keeps old document");
   check(Policy.Command("newDownload")&&Policy.Command("tasks")&&Policy.Command("settings")&&!Policy.Command("https://sample.invalid"),"bounded commands");
   string id=new string('a',32)+"-1",nonce="synthetic-nonce",request,channel;
   var message=new Dictionary<string,object>{{"id",id},{"nonce",nonce},{"channel","directoryPicker"},{"body",new Dictionary<string,object>{{"action","chooseDirectory"}}}};
   check(Policy.Request(message,nonce,out request,out channel),"directory request");
   message["nonce"]="foreign";check(!Policy.Request(message,nonce,out request,out channel),"nonce mismatch");message["nonce"]=nonce;
   message["id"]="1";check(!Policy.Request(message,nonce,out request,out channel),"document-scoped id required");message["id"]=id;
   message["extra"]=true;check(!Policy.Request(message,nonce,out request,out channel),"extra envelope rejected");message.Remove("extra");
   ((Dictionary<string,object>)message["body"])["path"]="C:\\synthetic";check(!Policy.Request(message,nonce,out request,out channel),"caller path rejected");
   check(!Policy.Request(null,nonce,out request,out channel),"null payload rejected");
   check(Policy.Quote("C:\\合成 路径\\")=="\"C:\\合成 路径\\\\\"","CLI Unicode trailing slash");
   check(Policy.Quote("\"")=="\"\\\"\"","CLI quote escaped");
   check(Policy.Filename("../../clip.ass")=="clip.ass"&&Policy.Filename("C:\\folder\\clip.ass")=="clip.ass","download filename leaf");
   check((NativeDialog.FolderFlags&0x20)!=0&&(NativeDialog.FolderFlags&0x200)==0,"single directory only");
   var meta=new Dictionary<string,object>{{"pid",1234},{"host","127.0.0.1"},{"port",53123},{"dataDirId","synthetic"}};
   check(BackendIdentity.Address(meta,1234)!=null,"owned backend identity");check(BackendIdentity.Address(meta,1235)==null,"foreign process rejected");
   meta["host"]="0.0.0.0";check(BackendIdentity.Address(meta,1234)==null,"non-loopback rejected");meta["host"]="127.0.0.1";
   meta["port"]=0;check(BackendIdentity.Address(meta,1234)==null,"invalid port rejected");meta["port"]=53123;
   var data=new Dictionary<string,object>{{"app","kamiyadown"},{"version","v2.4.0"},{"protocolVersion",2},{"dataDirId","synthetic"}};
   var health=new Dictionary<string,object>{{"success",true},{"data",data}};
   check(BackendIdentity.Health(meta,health),"matching health");data["dataDirId"]="other";check(!BackendIdentity.Health(meta,health),"profile mismatch rejected");data["dataDirId"]="synthetic";
   data["protocolVersion"]=1;check(!BackendIdentity.Health(meta,health),"protocol mismatch rejected");
   string fixture=Path.Combine(Path.GetDirectoryName(report),"owned-child-fixture");if(Directory.Exists(fixture))throw new IOException("Use a fresh fixture directory");Directory.CreateDirectory(fixture);
   var child=new OwnedChild();var exited=new System.Threading.ManualResetEventSlim();int exitCode=-1;
   child.Exited+=code=>{exitCode=code;exited.Set();};child.Start(Assembly.GetExecutingAssembly().Location,"--stdin-fixture",Path.Combine(fixture,"child.log"));
   check(child.Running,"only synthetic own child started");var clock=Stopwatch.StartNew();child.Stop().GetAwaiter().GetResult();
   check(!child.Running&&clock.ElapsedMilliseconds<5000,"stdin EOF shutdown");child.Stop().GetAwaiter().GetResult();
   check(exited.Wait(2000)&&exitCode==0,"normal exit distinguished from crash");
   var force=new OwnedChild();force.Start(Assembly.GetExecutingAssembly().Location,"--hang-fixture",Path.Combine(fixture,"force-child.log"));
   check(force.Running,"own unresponsive fixture started");var forceClock=Stopwatch.StartNew();force.Stop(100).GetAwaiter().GetResult();
   check(!force.Running&&forceClock.ElapsedMilliseconds<5000,"force cleanup limited to the owned process");
   check(AppearanceStore.Read(fixture)=="system","new profile appearance");
   AppearanceStore.Write(fixture,"dark");check(AppearanceStore.Read(fixture)=="dark","appearance survives origin changes");
   AppearanceStore.Write(fixture,"light");check(AppearanceStore.Read(fixture)=="light","atomic preference replacement");
   bool rejected=false;try{AppearanceStore.Write(fixture,"invalid");}catch(ArgumentException){rejected=true;}
   check(rejected&&AppearanceStore.Read(fixture)=="light","invalid preference preserves saved value");
   var reportObject=new{status="PASS",checks=count,gui=false,webviewEnvironmentCreated=false,networkServices=false,syntheticChildOnly=true,shutdownMilliseconds=clock.ElapsedMilliseconds,forceShutdownMilliseconds=forceClock.ElapsedMilliseconds};
   File.WriteAllText(report,Policy.Json.Serialize(reportObject));Console.WriteLine(Policy.Json.Serialize(reportObject));return 0;
  }
  static int ShortcutChecks(string report){
   int count=0;Action<bool,string> check=(pass,name)=>{if(!pass)throw new Exception("FAIL: "+name);count++;};
   check(Policy.Shortcut(78,true,false,false)=="newDownload"&&Policy.Shortcut(50,true,false,false)=="tasks"&&Policy.Shortcut(188,true,false,false)=="settings","business shortcuts");
   check(Policy.Shortcut(86,true,false,false)==null&&Policy.Shortcut(78,false,false,false)==null&&Policy.Shortcut(78,true,true,false)==null,"preserve editing and modifier combinations");
   check(Policy.Shortcut(37,false,false,true)=="back"&&Policy.Shortcut(39,false,false,true)=="forward"&&Policy.Shortcut(82,true,false,false)=="reload","focused view navigation");
   check(Policy.Shortcut(187,true,true,false)=="zoomIn"&&Policy.Shortcut(189,true,false,false)=="zoomOut"&&Policy.Shortcut(48,true,false,false)=="zoomReset","zoom shortcuts");
   var result=new{status="PASS",checks=count,scope="new shortcuts only; reuse locked b07 63-check evidence",gui=false,webviewEnvironmentCreated=false,networkServices=false};
   File.WriteAllText(report,Policy.Json.Serialize(result));Console.WriteLine(Policy.Json.Serialize(result));return 0;
  }
 }
}
