// SPDX-License-Identifier: AGPL-3.0-only
using System;
using System.IO;
using System.Linq;
using System.Windows.Forms;

namespace KamiyaDown.Desktop {
 static class Program {
  static string Value(string[] args,string key){int i=Array.IndexOf(args,key);return i>=0&&i+1<args.Length?args[i+1]:null;}
  [STAThread] static int Main(string[] args){
   // These branches execute before any Form, browser environment or backend exists.
   if(args.Contains("--stdin-fixture")){Console.In.ReadToEnd();return 0;}
   if(args.Contains("--hang-fixture")){Console.In.ReadToEnd();System.Threading.Thread.Sleep(30000);return 0;}
   if(args.Contains("--self-test")){
    try{return NativeTests.Run(Value(args,"--report"),args.Contains("--shortcuts-only"));}catch(Exception error){Console.Error.WriteLine(error);return 1;}
   }
   if(args.Contains("--help")){Console.WriteLine("KamiyaDown.exe [--data-dir PATH] | --self-test --report NEW_JSON_PATH");return 0;}
   try{
    string data=Value(args,"--data-dir");
    if(data==null)data=Environment.GetEnvironmentVariable("KAMIYADOWN_ACCEPTANCE")=="1"?
     Path.Combine(Path.GetTempPath(),"kamiyadown-desktop-"+Guid.NewGuid().ToString("N")):
     Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData),"KamiyaDown","Desktop");
    data=Path.GetFullPath(data);
    Application.EnableVisualStyles();Application.SetCompatibleTextRenderingDefault(false);
    bool fixture=Environment.GetEnvironmentVariable("KAMIYADOWN_ACCEPTANCE")=="1"&&args.Contains("--acceptance-fixture");
    var host=new DesktopHost(data,Path.Combine(AppDomain.CurrentDomain.BaseDirectory,"kamiyadown-service.exe"),fixture);
    Application.Run(host.Root);return 0;
   }catch(Exception error){MessageBox.Show("无法打开 KamiyaDown："+error.Message,"KamiyaDown",MessageBoxButtons.OK,MessageBoxIcon.Error);return 1;}
  }
 }
}
