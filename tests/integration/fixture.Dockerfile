FROM python:3.12-alpine
RUN apk add --no-cache git openssl
COPY model.py /
CMD ["python", "/model.py"]
