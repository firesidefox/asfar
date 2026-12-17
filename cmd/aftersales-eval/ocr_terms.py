"""Reduce local Vision output to a fixed technical vocabulary before any persistence."""
import argparse
from collections import Counter
import json
import os
from pathlib import Path
import re
import sys
import unicodedata

WORDS = """
安全认证网关 认证网关 版本号 主备 主机 备机 主节点 备节点 负载均衡 双机 集群 同步 时间同步
运行日志 操作日志 管理日志 访问日志 日志审计 日志导出 日志管理 诊断 监控 管理页面 管理后台
业务管理 访问控制 访问策略 系统管理 系统维护 系统配置 网络配置 系统监控 用户管理 应用管理 安全管理 配置管理
资源管理 证书管理 密码管理 策略管理 认证管理 监控与告警 设备管理 系统设置 网卡配置 硬件信息 接口状态
代理服务 代理资源 代理配置 代理模式 反向代理 正向代理 代理转发 发布模式 资源发布 后端服务 端口映射
协议转换 端口聚合 端口占用 虚拟主机 虚拟服务 虚拟地址 地址池 域名解析 域名管理 路由配置
登录 退出登录 登录失败 认证失败 认证方式 用户认证 身份认证 双向认证 单向认证 账号锁定 账户锁定
账号被锁定 用户不存在 用户已被禁用 验证码 签名验签 用户名密码 自定义 访问权限 单点登录 门户
证书 证书链 证书校验失败 签名证书 加密证书 根证书 证书请求 证书过期 站点证书 服务器证书
用户证书 客户端证书 证书包 证书导入 证书验证失败 证书无效 证书吊销 证书未找到 密码机 密码设备
密钥管理 隧道 远程接入 策略下载 授权 授权文件 授权过期 许可证 容器 磁盘 内存 网络 连接数
会话管理 会话超时 心跳 重启 关机 备份 恢复 升级 安装 补丁 系统自检 开机 发送失败 加载失败 启动失败
刷新失败 连接超时 连接失败 无法连接 网络异常 服务器错误 系统错误 请求失败 服务异常 服务不可用
无法访问 拒绝访问 无权限 配置失败 保存失败 导入失败 导出失败 资源不存在 不兼容 解析失败
错误码 提示信息 跨域 响应头 请求头 长连接 连接重置
""".split()
TECH = """
NSAG AISG VPN L3VPN SSLVPN IPSEC SSL TLS UKEY OneConnect CoreDNS DNS SNMP NTP UDP TCP HTTP HTTPS
LDAP LDAPs MFA SSO SSH SMTP HAProxy nginx Docker Redis Keepalived InfluxDB PostgreSQL MySQL
RMS TRP TRPD PPS DMS KMS Console NETMAN OCSP CA CRL PKI PFX PEM RSA SM2 SM3 SM4 CPU OOM OOMKilled
CORS HSTS WebSocket Host SNI Cookie SameSite X-Forwarded-Proto X-Forwarded-For Syslog JWT License
502 504 503 500 495 496 413 414 404 403 401 302 301 ERR_CONNECTION_RESET ERR_EMPTY_RESPONSE
ERR_CONNECTION_REFUSED ERR_CONNECTION_TIMED_OUT ERR_SSL_PROTOCOL_ERROR connection refused
""".split()
TECH += ["bad gateway","gateway timeout","not found","connection timed out","connection refused","access denied","forbidden"]
tokens = re.compile("|".join(map(re.escape, sorted(WORDS, key=len, reverse=True))) +
                    r"|(?<![A-Za-z0-9_.-])(?:"+"|".join(map(re.escape,TECH))+r")(?![A-Za-z0-9_.-])", re.I)
canonical = {word.lower(): word for word in WORDS+TECH}
pattern = re.compile(r"tmp-\d{8}-([a-f0-9]{24})\.(png|jpg|jpeg)")


def terms(raw):
    raw = unicodedata.normalize("NFKC", raw)
    # Rebuild using canonical tokens only. Never return unknown OCR fragments,
    # account details, network addresses, paths or arbitrary digits.
    found = list(dict.fromkeys(canonical[m[0].lower()] for m in tokens.finditer(raw) if m[0].lower() in canonical))
    if re.search(r"NSAG|网关|版本号|软件版本", raw, re.I):
        versions = re.findall(r"(?<![0-9.])7\.0\.\d{1,2}\.\d{1,2}(?![0-9.\-])",raw)
        if len(set(versions)) == 1:
            found.append(versions[0])
    return " ".join(found[:32])


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", type=Path, required=True)
    args = ap.parse_args()
    os.umask(0o077)
    stats = Counter()
    with args.out.open("x",encoding="utf-8") as f:
        for line in sys.stdin:
            row=json.loads(line)
            match=pattern.fullmatch(row["file"])
            if not match:
                raise ValueError("unexpected OCR input name")
            text=terms(row["text"]) if row["status"] == "ok" else ""
            stats["usable" if text else ("no_terms" if row["status"]=="ok" else "failed")] += 1
            print(json.dumps({match[1]:text},ensure_ascii=False), file=f,flush=True)
    print(json.dumps(dict(stats)))
