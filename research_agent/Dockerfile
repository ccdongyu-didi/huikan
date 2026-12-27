FROM python:3.12-slim
COPY requirements.txt /
RUN pip install --no-cache-dir -r /requirements.txt
USER 65534
ENTRYPOINT ["python","-I","-B","-"]
