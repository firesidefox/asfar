#!/usr/bin/env python3
"""
Asfar MCP Server Package

A Model Context Protocol server that provides access to the Asfar knowledge management API.
"""

__version__ = "1.1.1"
__author__ = "WeKnora Team"
__description__ = "Asfar MCP Server - Model Context Protocol server for Asfar API"

from weknora_mcp_server import WeKnoraClient, run

__all__ = ["WeKnoraClient", "run"]
