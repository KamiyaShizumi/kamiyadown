// SPDX-License-Identifier: AGPL-3.0-only
using System;
using System.IO;
using System.Text;
namespace KamiyaDown.Desktop {
 public static class AppearanceStore {
  public static bool Valid(string value){return value=="system"||value=="light"||value=="dark";}
  public static string Read(string directory){
   try{string path=Path.Combine(directory,"appearance.txt");if(!File.Exists(path)||new FileInfo(path).Length>16||(File.GetAttributes(path)&FileAttributes.ReparsePoint)!=0)return "system";
    string value=File.ReadAllText(path);return Valid(value)?value:"system";}catch{return "system";}
  }
  public static void Write(string directory,string value){
   if(!Valid(value))throw new ArgumentException("Invalid appearance");
   string path=Path.Combine(directory,"appearance.txt"),temp=path+"."+Guid.NewGuid().ToString("N")+".tmp";
   if(File.Exists(path)&&(File.GetAttributes(path)&FileAttributes.ReparsePoint)!=0)throw new IOException("Appearance path is not a regular file");
   try{File.WriteAllText(temp,value,new UTF8Encoding(false));if(File.Exists(path))File.Replace(temp,path,null);else File.Move(temp,path);}
   finally{if(File.Exists(temp))File.Delete(temp);}
  }
 }
}
